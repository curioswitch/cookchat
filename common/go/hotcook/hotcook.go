// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

// Package hotcook reads Sharp Hot Cook recipes from the COCORO KITCHEN recipe site.
//
// The site renders recipes in the browser from a JSON API that is not documented or
// versioned, so responses are decoded leniently and callers must be prepared for
// errors if the API changes.
package hotcook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

const (
	// DefaultModel is the Hot Cook model recipes are looked up for.
	DefaultModel = "KN-HW16E"

	// SiteURL is the base URL of the COCORO KITCHEN recipe site.
	SiteURL = "https://cocoroplus.jp.sharp/kitchen/recipe"

	listTTL     = 24 * time.Hour
	listLimit   = 2000
	maxBodySize = 4 << 20
)

// RecipeURL returns the URL of the page for a recipe on the given model.
func RecipeURL(model, code string) string {
	return SiteURL + "/hotcook/" + url.PathEscape(model) + "/" + url.PathEscape(code)
}

// Summary identifies a recipe in a listing.
type Summary struct {
	// Code is the recipe code, such as R4007.
	Code string
	// Title is the title of the recipe.
	Title string
}

// Client reads recipes from COCORO KITCHEN.
type Client struct {
	httpClient *http.Client
	baseURL    string
	now        func() time.Time

	mu    sync.Mutex
	lists map[string]cachedList
}

type cachedList struct {
	recipes   []Summary
	fetchedAt time.Time
}

// NewClient returns a Client that uses httpClient for requests.
func NewClient(httpClient *http.Client) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    SiteURL + "/api",
		now:        time.Now,
		lists:      make(map[string]cachedList),
	}
}

type searchRequest struct {
	Offset      int      `json:"offset"`
	Limit       int      `json:"limit"`
	Search      string   `json:"search"`
	Models      []string `json:"models"`
	CookTime    string   `json:"cooktime"`
	Reservation bool     `json:"reservation"`
	IgnoreText  string   `json:"ignore_text"`
	Purposes    []string `json:"purposes"`
	Categories  []string `json:"categories"`
	Genres      []string `json:"genres"`
}

type searchResponse struct {
	Recipes []struct {
		Code    string `json:"code"`
		Title   string `json:"title"`
		Hotcook bool   `json:"hotcook"`
	} `json:"recipes"`
}

// List returns all Hot Cook recipes available for model. Results are cached for a day
// since the catalog rarely changes and is the same for every user.
func (c *Client) List(ctx context.Context, model string) ([]Summary, error) {
	c.mu.Lock()
	cached, ok := c.lists[model]
	c.mu.Unlock()
	if ok && c.now().Sub(cached.fetchedAt) < listTTL {
		return cached.recipes, nil
	}

	body, err := json.Marshal(searchRequest{
		Limit:      listLimit,
		Models:     []string{model},
		Purposes:   []string{},
		Categories: []string{},
		Genres:     []string{},
	})
	if err != nil {
		return nil, fmt.Errorf("hotcook: marshalling search request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/recipe/search", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("hotcook: creating search request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	var res searchResponse
	if err := c.do(req, &res); err != nil {
		return nil, fmt.Errorf("hotcook: listing recipes for %s: %w", model, err)
	}

	recipes := make([]Summary, 0, len(res.Recipes))
	for _, r := range res.Recipes {
		if !r.Hotcook || r.Code == "" || r.Title == "" {
			continue
		}
		recipes = append(recipes, Summary{Code: r.Code, Title: r.Title})
	}
	if len(recipes) == 0 {
		return nil, fmt.Errorf("hotcook: no recipes returned for %s", model)
	}

	c.mu.Lock()
	c.lists[model] = cachedList{recipes: recipes, fetchedAt: c.now()}
	c.mu.Unlock()
	return recipes, nil
}

type detailResponse struct {
	Name        string `json:"name"`
	CookingTime string `json:"cookingTime"`
	Quantity    string `json:"quantity"`
	Materials   []struct {
		Name     string  `json:"name"`
		Group    *string `json:"group"`
		Quantity *string `json:"quantity"`
	} `json:"materials"`
	MaterialAppendices []string `json:"material_appendices"`
	Methods            []struct {
		OrderNumber int     `json:"orderNumber"`
		Text        *string `json:"text"`
		Type        struct {
			Type string `json:"type"`
		} `json:"type"`
	} `json:"methods"`
}

// Recipe returns the content of the recipe with the given code as published for model.
func (c *Client) Recipe(ctx context.Context, model, code string) (*cookchatdb.RecipeContent, error) {
	u := c.baseURL + "/recipe/" + url.PathEscape(code) + "/" + url.PathEscape(model)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("hotcook: creating recipe request: %w", err)
	}

	var res detailResponse
	if err := c.do(req, &res); err != nil {
		return nil, fmt.Errorf("hotcook: fetching recipe %s for %s: %w", code, model, err)
	}

	content := recipeContent(&res)
	if content.Title == "" || len(content.Ingredients)+len(content.AdditionalIngredients) == 0 || len(content.Steps) == 0 {
		return nil, fmt.Errorf("hotcook: recipe %s for %s is missing a title, ingredients, or steps", code, model)
	}
	content.SourceURL = RecipeURL(model, code)
	return content, nil
}

func (c *Client) do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	res, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sending request: %w", err)
	}
	defer res.Body.Close() //nolint:errcheck // Nothing to do about a failed close of a read body.

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBodySize))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

func recipeContent(res *detailResponse) *cookchatdb.RecipeContent {
	content := &cookchatdb.RecipeContent{
		Title:       strings.TrimSpace(res.Name),
		ServingSize: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(res.Quantity), "材料：")),
	}

	// Ingredients without a group are the main ones; groups keep their order of appearance.
	sections := map[string]int{}
	for _, m := range res.Materials {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			continue
		}
		ingredient := cookchatdb.RecipeIngredient{Name: name}
		if m.Quantity != nil {
			ingredient.Quantity = strings.TrimSpace(*m.Quantity)
		}
		group := ""
		if m.Group != nil {
			group = strings.TrimSpace(*m.Group)
		}
		if group == "" {
			content.Ingredients = append(content.Ingredients, ingredient)
			continue
		}
		idx, ok := sections[group]
		if !ok {
			idx = len(content.AdditionalIngredients)
			sections[group] = idx
			content.AdditionalIngredients = append(content.AdditionalIngredients, cookchatdb.IngredientSection{Title: group})
		}
		content.AdditionalIngredients[idx].Ingredients = append(content.AdditionalIngredients[idx].Ingredients, ingredient)
	}

	content.Steps = steps(res)

	var notes []string
	if t := strings.TrimSpace(res.CookingTime); t != "" {
		notes = append(notes, "調理時間："+t)
	}
	for _, a := range res.MaterialAppendices {
		if a = strings.TrimSpace(a); a != "" {
			notes = append(notes, a)
		}
	}
	content.Notes = strings.Join(notes, "\n")

	return content
}

// steps merges the entries of each numbered step. A step is split into several entries:
// instruction text, the menu operation to perform on the appliance, and photos with
// captions and links, of which only the text and the menu operation are kept.
func steps(res *detailResponse) []cookchatdb.RecipeStep {
	var order []int
	texts := map[int][]string{}
	for i, m := range res.Methods {
		if !strings.HasPrefix(m.Type.Type, "text") || m.Type.Type == "text.K" || m.Text == nil {
			continue
		}
		// Text directly before a photo is its caption, such as (加熱前).
		if i+1 < len(res.Methods) && res.Methods[i+1].Type.Type == "image" && res.Methods[i+1].OrderNumber == m.OrderNumber {
			continue
		}
		// Menu operations separate their parts with #.
		text := strings.Join(strings.Fields(strings.ReplaceAll(cleanText(*m.Text), "#", " ")), " ")
		if text == "" {
			continue
		}
		if _, ok := texts[m.OrderNumber]; !ok {
			order = append(order, m.OrderNumber)
		}
		texts[m.OrderNumber] = append(texts[m.OrderNumber], text)
	}
	slices.Sort(order)

	result := make([]cookchatdb.RecipeStep, len(order))
	for i, n := range order {
		result[i] = cookchatdb.RecipeStep{Description: strings.Join(texts[n], " ")}
	}
	return result
}

// cleanText removes zero-width characters the site uses for spacing.
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return -1
		default:
			return r
		}
	}, s)
}

// Title marks a recipe title as a Hot Cook recipe so it stands out wherever the recipe
// is listed and is found when searching for ホットクック.
func Title(title string) string {
	if strings.Contains(title, "ホットクック") {
		return title
	}
	return "【ホットクック】" + title
}
