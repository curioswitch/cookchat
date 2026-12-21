// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

// Package recolte reads recipes for the récolte automatic cooking pot (自動調理ポット)
// from the manufacturer's recipe site.
//
// Recipes are parsed from the site's HTML, so callers must be prepared for errors if
// the pages change.
package recolte

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

const (
	// ProductName is the name of the appliance recipes are looked up for.
	ProductName = "自動調理ポット"

	// SiteURL is the base URL of the récolte site.
	SiteURL = "https://recolte-jp.com"

	// listPath is the recipe search for the automatic cooking pot, which is product 23768.
	listPath = "/?s=&item=23768&post_type=recipe"

	listTTL     = 24 * time.Hour
	maxBodySize = 4 << 20
)

var (
	recipeLinkPattern = regexp.MustCompile(`/recipe/(\d+)/?$`)
	recipeIDPattern   = regexp.MustCompile(`^\d+$`)
)

// RecipeURL returns the URL of the page for the recipe with the given ID.
func RecipeURL(id string) string {
	return SiteURL + "/recipe/" + id + "/"
}

// Summary identifies a recipe in a listing.
type Summary struct {
	// ID is the numeric ID of the recipe.
	ID string
	// Title is the title of the recipe.
	Title string
}

// Client reads recipes from the récolte site.
type Client struct {
	httpClient *http.Client
	baseURL    string
	now        func() time.Time

	mu        sync.Mutex
	list      []Summary
	fetchedAt time.Time
}

// NewClient returns a Client that uses httpClient for requests.
func NewClient(httpClient *http.Client) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    SiteURL,
		now:        time.Now,
	}
}

// List returns all recipes for the automatic cooking pot. Results are cached for a day
// since the catalog rarely changes and is the same for every user.
func (c *Client) List(ctx context.Context) ([]Summary, error) {
	c.mu.Lock()
	list, fetchedAt := c.list, c.fetchedAt
	c.mu.Unlock()
	if list != nil && c.now().Sub(fetchedAt) < listTTL {
		return list, nil
	}

	doc, err := c.get(ctx, c.baseURL+listPath)
	if err != nil {
		return nil, fmt.Errorf("recolte: listing recipes: %w", err)
	}

	seen := map[string]struct{}{}
	var recipes []Summary
	for n := range doc.Descendants() {
		if n.DataAtom != atom.H3 || !hasClass(n, "c-article_ttl") {
			continue
		}
		link := findFirst(n, func(n *html.Node) bool { return n.DataAtom == atom.A })
		if link == nil {
			continue
		}
		m := recipeLinkPattern.FindStringSubmatch(attr(link, "href"))
		title := text(link)
		if m == nil || title == "" {
			continue
		}
		if _, ok := seen[m[1]]; ok {
			continue
		}
		seen[m[1]] = struct{}{}
		recipes = append(recipes, Summary{ID: m[1], Title: title})
	}
	if len(recipes) == 0 {
		return nil, errors.New("recolte: no recipes found in listing")
	}

	c.mu.Lock()
	c.list, c.fetchedAt = recipes, c.now()
	c.mu.Unlock()
	return recipes, nil
}

// Recipe returns the content of the recipe with the given ID. It returns an error if
// the recipe is not for the automatic cooking pot.
func (c *Client) Recipe(ctx context.Context, id string) (*cookchatdb.RecipeContent, error) {
	if !recipeIDPattern.MatchString(id) {
		return nil, fmt.Errorf("recolte: invalid recipe ID %q", id)
	}

	doc, err := c.get(ctx, c.baseURL+"/recipe/"+id+"/")
	if err != nil {
		return nil, fmt.Errorf("recolte: fetching recipe %s: %w", id, err)
	}

	product := findFirst(doc, func(n *html.Node) bool { return hasClass(n, "c-item_name") })
	if product == nil || !strings.Contains(text(product), ProductName) {
		return nil, fmt.Errorf("recolte: recipe %s is not for the %s", id, ProductName)
	}

	content := &cookchatdb.RecipeContent{SourceURL: RecipeURL(id)}
	if n := findFirst(doc, func(n *html.Node) bool { return hasClass(n, "c-single_ttl") }); n != nil {
		content.Title = text(n)
	}
	if n := findFirst(doc, func(n *html.Node) bool { return hasClass(n, "c-single_lead") }); n != nil {
		content.Description = text(n)
	}

	var notes []string
	for box := range doc.Descendants() {
		if !hasClass(box, "p-recipes_box") {
			continue
		}
		heading := findFirst(box, func(n *html.Node) bool { return hasClass(n, "p-recipes_ttl") })
		if heading == nil {
			continue
		}
		title := text(heading)
		items := boxItems(box)
		if len(items) == 0 {
			continue
		}

		switch {
		case title == "作り方":
			for _, item := range items {
				content.Steps = append(content.Steps, cookchatdb.RecipeStep{Description: item})
			}
		case strings.HasPrefix(title, "材料を"):
			// Guidance such as the order to add ingredients in, not an ingredient list.
			notes = append(notes, title+"："+strings.Join(items, " "))
		case strings.HasPrefix(title, "材料") && len(content.Ingredients) == 0:
			content.ServingSize = strings.TrimSpace(strings.TrimPrefix(title, "材料"))
			content.Ingredients = ingredients(items)
		default:
			content.AdditionalIngredients = append(content.AdditionalIngredients, cookchatdb.IngredientSection{
				Title:       title,
				Ingredients: ingredients(items),
			})
		}
	}
	if len(content.Ingredients) == 0 && len(content.AdditionalIngredients) > 0 {
		// Some recipes head the ingredient list with only the serving size, such as 作りやすい分量.
		first := content.AdditionalIngredients[0]
		content.ServingSize = first.Title
		content.Ingredients = first.Ingredients
		content.AdditionalIngredients = content.AdditionalIngredients[1:]
	}
	content.Notes = strings.Join(notes, "\n")

	if content.Title == "" || len(content.Ingredients) == 0 || len(content.Steps) == 0 {
		return nil, fmt.Errorf("recolte: recipe %s is missing a title, ingredients, or steps", id)
	}
	return content, nil
}

func (c *Client) get(ctx context.Context, url string) (*html.Node, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}
	defer res.Body.Close() //nolint:errcheck // Nothing to do about a failed close of a read body.

	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", res.StatusCode)
	}
	doc, err := html.Parse(io.LimitReader(res.Body, maxBodySize))
	if err != nil {
		return nil, fmt.Errorf("parsing page: %w", err)
	}
	return doc, nil
}

// boxItems returns the text of each list item in a recipe box, without step numbers.
func boxItems(box *html.Node) []string {
	var items []string
	for li := range box.Descendants() {
		if li.DataAtom != atom.Li {
			continue
		}
		var parts []string
		for n := range li.Descendants() {
			if hasClass(n, "p-recipes_check_txt") {
				if t := text(n); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) > 0 {
			items = append(items, strings.Join(parts, " "))
		}
	}
	return items
}

// ingredients splits items written as "name…quantity".
func ingredients(items []string) []cookchatdb.RecipeIngredient {
	result := make([]cookchatdb.RecipeIngredient, len(items))
	for i, item := range items {
		name, quantity := item, ""
		if idx := strings.LastIndex(item, "…"); idx >= 0 {
			name, quantity = item[:idx], item[idx+len("…"):]
		}
		result[i] = cookchatdb.RecipeIngredient{
			Name:     strings.TrimSpace(strings.TrimRight(name, "…")),
			Quantity: strings.TrimSpace(quantity),
		}
	}
	return result
}

func findFirst(root *html.Node, match func(*html.Node) bool) *html.Node {
	for n := range root.Descendants() {
		if n.Type == html.ElementNode && match(n) {
			return n
		}
	}
	return nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	return slices.Contains(strings.Fields(attr(n, "class")), class)
}

// text returns the visible text under n with whitespace collapsed. Fallback content for
// browsers without JavaScript is skipped since it duplicates other elements.
func text(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			sb.WriteString(n.Data)
		case n.DataAtom == atom.Br:
			sb.WriteString(" ")
		case n.DataAtom == atom.Noscript || n.DataAtom == atom.Script || n.DataAtom == atom.Style:
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(strings.ReplaceAll(sb.String(), "\u3000", " ")), " ")
}

// Title marks a recipe title as a récolte automatic cooking pot recipe. The brand is
// included so the recipe is found when searching for either レコルト or 自動調理ポット.
func Title(title string) string {
	if strings.Contains(title, "レコルト") {
		return title
	}
	return "【レコルト" + ProductName + "】" + strings.TrimPrefix(title, "【"+ProductName+"】")
}
