// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package listrecipes

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	discoveryengine "cloud.google.com/go/discoveryengine/apiv1"
	"cloud.google.com/go/discoveryengine/apiv1/discoveryenginepb"
	"cloud.google.com/go/firestore"
	"github.com/curioswitch/go-usegcp/middleware/firebaseauth"

	"github.com/curioswitch/cookchat/common/cookchatdb"
	frontendapi "github.com/curioswitch/cookchat/frontend/api/go"
	"github.com/curioswitch/cookchat/frontend/server/internal/i18n"
)

const (
	recipePageSize               = 5
	recommendationCandidateCount = 20
	recommendationCount          = 4
	applianceCacheTTL            = 5 * time.Minute
)

func NewHandler(store *firestore.Client, search *discoveryengine.SearchClient, searchEngine string) *Handler {
	return &Handler{
		store:        store,
		search:       search,
		searchEngine: searchEngine,
	}
}

type Handler struct {
	store        *firestore.Client
	search       *discoveryengine.SearchClient
	searchEngine string

	applianceMu    sync.Mutex
	applianceCache map[frontendapi.RecipeAppliance]applianceRecipes
}

func (h *Handler) ListRecipes(ctx context.Context, req *frontendapi.ListRecipesRequest) (*frontendapi.ListRecipesResponse, error) {
	if sources := applianceSources(req.GetAppliance()); len(sources) > 0 {
		return h.listApplianceRecipes(ctx, req, sources)
	}

	// TODO: Consider only using search service even without query.
	if req.GetQuery() != "" {
		return h.searchRecipes(ctx, req)
	}

	isRecommendationPage := !req.GetBookmarks() && req.GetPagination().GetLastId() == ""
	var recipeDocs []*firestore.DocumentSnapshot
	var lastBookmark time.Time

	if req.GetBookmarks() {
		q := h.store.Collection("users").Doc(firebaseauth.TokenFromContext(ctx).UID).Collection("bookmarks").Query
		if lts := req.GetPagination().GetLastTimestampNanos(); lts != 0 {
			ts := time.Unix(0, lts)
			q = q.Where("createdAt", "<", ts)
		}
		q = q.OrderBy("createdAt", firestore.Desc).Limit(recipePageSize)
		bookmarkDocs, err := q.Documents(ctx).GetAll()
		if err != nil {
			return nil, fmt.Errorf("listrecipes: getting bookmarks from firestore: %w", err)
		}
		if len(bookmarkDocs) == 0 {
			return &frontendapi.ListRecipesResponse{}, nil
		}

		recipeIDs := make([]string, 0, len(bookmarkDocs))
		for _, doc := range bookmarkDocs {
			var bookmark cookchatdb.RecipeBookmark
			if err := doc.DataTo(&bookmark); err != nil {
				return nil, fmt.Errorf("listrecipes: unmarshalling bookmark: %w", err)
			}
			recipeIDs = append(recipeIDs, bookmark.RecipeID)
			lastBookmark = bookmark.CreatedAt
		}

		nonUserDocs, err := h.store.Collection("recipes").Query.Where("id", "in", recipeIDs).Documents(ctx).GetAll()
		if err != nil {
			return nil, fmt.Errorf("listrecipes: getting bookmarked recipes from firestore: %w", err)
		}
		recipeDocs = append(recipeDocs, nonUserDocs...)
	} else {
		q := h.store.Collection("recipes").Query
		q = q.WhereEntity(firestore.PropertyFilter{
			Path:     "source",
			Operator: "not-in",
			// Appliance recipes are only useful to users who own the appliance, so they
			// are left out of browsing and recommendations. Search still finds them.
			Value: []any{
				cookchatdb.RecipeSourceAI,
				cookchatdb.RecipeSourceUser,
				cookchatdb.RecipeSourceHotcook,
				cookchatdb.RecipeSourceTarosuke,
				cookchatdb.RecipeSourceRecolte,
			},
		})
		if lid := req.GetPagination().GetLastId(); lid != "" {
			q = q.Where("id", ">", lid)
		}
		limit := recipePageSize
		if isRecommendationPage {
			// Firestore has no native random ordering. Approximate it by choosing
			// from a larger prefix until recipes have a stored random sort field.
			limit = recommendationCandidateCount
		}
		q = q.OrderBy("id", firestore.Asc).Limit(limit)
		nonUserDocs, err := q.Documents(ctx).GetAll()
		if err != nil {
			return nil, fmt.Errorf("listrecipes: getting recipes from firestore: %w", err)
		}
		recipeDocs = append(recipeDocs, nonUserDocs...)
	}

	if len(recipeDocs) == 0 {
		return &frontendapi.ListRecipesResponse{}, nil
	}

	lng := i18n.UserLanguage(ctx)

	snippets := make([]*frontendapi.RecipeSnippet, 0, len(recipeDocs))
	for _, doc := range recipeDocs {
		var recipe cookchatdb.Recipe
		if err := doc.DataTo(&recipe); err != nil {
			return nil, fmt.Errorf("listrecipes: unmarshalling recipe: %w", err)
		}

		if recipe.Status == cookchatdb.RecipeStatusProcessing {
			continue
		}

		snippets = append(snippets, recipeSnippet(&recipe, lng))
	}

	var lastRecipeID string
	if !req.GetBookmarks() && len(snippets) > 0 {
		// Capture the pagination boundary before removing recommendations from
		// the listed recipes.
		lastRecipeID = snippets[len(snippets)-1].GetId()
	}

	var recommendations []*frontendapi.RecipeSnippet
	if isRecommendationPage {
		snippets, recommendations = splitRecommendations(snippets, recommendationCount)
	}

	token := &frontendapi.Pagination{}
	if req.GetBookmarks() && !lastBookmark.IsZero() {
		token.LastTimestampNanos = lastBookmark.UnixNano()
	} else if lastRecipeID != "" {
		token.LastId = lastRecipeID
	}

	return &frontendapi.ListRecipesResponse{
		Recipes:         snippets,
		Recommendations: recommendations,
		Pagination:      token,
	}, nil
}

// recipeSnippet returns the list view of a recipe in the given language.
func recipeSnippet(recipe *cookchatdb.Recipe, lng string) *frontendapi.RecipeSnippet {
	cnt := recipe.LocalizedContent[lng]
	if cnt == nil {
		cnt = &recipe.Content
	}

	names := make([]string, len(cnt.Ingredients))
	for i, ingredient := range cnt.Ingredients {
		names[i] = ingredient.Name
	}

	return &frontendapi.RecipeSnippet{
		Id:       recipe.ID,
		Title:    cnt.Title,
		Summary:  strings.Join(names, "・"),
		ImageUrl: recipe.ImageURL,
	}
}

// applianceSources returns the recipe sources that hold recipes for an appliance.
func applianceSources(appliance frontendapi.RecipeAppliance) []cookchatdb.RecipeSource {
	switch appliance {
	case frontendapi.RecipeAppliance_RECIPE_APPLIANCE_HOTCOOK:
		return []cookchatdb.RecipeSource{cookchatdb.RecipeSourceHotcook, cookchatdb.RecipeSourceTarosuke}
	case frontendapi.RecipeAppliance_RECIPE_APPLIANCE_RECOLTE:
		return []cookchatdb.RecipeSource{cookchatdb.RecipeSourceRecolte}
	case frontendapi.RecipeAppliance_RECIPE_APPLIANCE_UNSPECIFIED:
		return nil
	default:
		return nil
	}
}

// listApplianceRecipes lists the recipes for an appliance. These are filtered by their
// source rather than through the search service, which returns loosely related recipes
// when nothing matches and so cannot guarantee a recipe is for the appliance.
func (h *Handler) listApplianceRecipes(ctx context.Context, req *frontendapi.ListRecipesRequest, sources []cookchatdb.RecipeSource) (*frontendapi.ListRecipesResponse, error) {
	recipes, err := h.applianceRecipes(ctx, req.GetAppliance(), sources)
	if err != nil {
		return nil, err
	}

	lng := i18n.UserLanguage(ctx)
	terms := strings.Fields(strings.ToLower(req.GetQuery()))
	page, more := pageAfter(recipes, req.GetPagination().GetLastId(), recipePageSize, func(recipe *cookchatdb.Recipe) bool {
		return matchesTerms(recipe, lng, terms)
	})

	res := &frontendapi.ListRecipesResponse{}
	for _, recipe := range page {
		res.Recipes = append(res.Recipes, recipeSnippet(recipe, lng))
	}
	if more {
		res.Pagination = &frontendapi.Pagination{LastId: page[len(page)-1].ID}
	}
	return res, nil
}

type applianceRecipes struct {
	recipes   []*cookchatdb.Recipe
	fetchedAt time.Time
}

// applianceRecipes returns all active recipes of the sources, ordered by ID. There are
// only a few hundred per appliance and they rarely change, so they are loaded together
// and kept for a few minutes instead of being queried page by page.
func (h *Handler) applianceRecipes(ctx context.Context, appliance frontendapi.RecipeAppliance, sources []cookchatdb.RecipeSource) ([]*cookchatdb.Recipe, error) {
	h.applianceMu.Lock()
	cached, ok := h.applianceCache[appliance]
	h.applianceMu.Unlock()
	if ok && time.Since(cached.fetchedAt) < applianceCacheTTL {
		return cached.recipes, nil
	}

	values := make([]any, len(sources))
	for i, source := range sources {
		values[i] = source
	}
	docs, err := h.store.Collection("recipes").Where("source", "in", values).Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("listrecipes: getting appliance recipes from firestore: %w", err)
	}

	recipes := make([]*cookchatdb.Recipe, 0, len(docs))
	for _, doc := range docs {
		var recipe cookchatdb.Recipe
		if err := doc.DataTo(&recipe); err != nil {
			return nil, fmt.Errorf("listrecipes: unmarshalling recipe: %w", err)
		}
		if recipe.Status == cookchatdb.RecipeStatusProcessing {
			continue
		}
		recipes = append(recipes, &recipe)
	}
	slices.SortFunc(recipes, func(a, b *cookchatdb.Recipe) int { return strings.Compare(a.ID, b.ID) })

	h.applianceMu.Lock()
	if h.applianceCache == nil {
		h.applianceCache = map[frontendapi.RecipeAppliance]applianceRecipes{}
	}
	h.applianceCache[appliance] = applianceRecipes{recipes: recipes, fetchedAt: time.Now()}
	h.applianceMu.Unlock()
	return recipes, nil
}

// matchesTerms returns whether every term appears in the recipe's title, description,
// or ingredient names, in either the user's language or the recipe's own. Terms must be
// lower case.
func matchesTerms(recipe *cookchatdb.Recipe, lng string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}

	var text strings.Builder
	for _, cnt := range []*cookchatdb.RecipeContent{&recipe.Content, recipe.LocalizedContent[lng]} {
		if cnt == nil {
			continue
		}
		text.WriteString(cnt.Title)
		text.WriteString("\n")
		text.WriteString(cnt.Description)
		for _, ingredient := range cnt.Ingredients {
			text.WriteString("\n")
			text.WriteString(ingredient.Name)
		}
		for _, section := range cnt.AdditionalIngredients {
			for _, ingredient := range section.Ingredients {
				text.WriteString("\n")
				text.WriteString(ingredient.Name)
			}
		}
		text.WriteString("\n")
	}
	haystack := strings.ToLower(text.String())
	for _, term := range terms {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

// pageAfter returns up to size matching recipes whose ID comes after lastID, and whether
// more matching recipes follow them. recipes must be ordered by ID.
func pageAfter(recipes []*cookchatdb.Recipe, lastID string, size int, match func(*cookchatdb.Recipe) bool) ([]*cookchatdb.Recipe, bool) {
	var page []*cookchatdb.Recipe
	for _, recipe := range recipes {
		if lastID != "" && recipe.ID <= lastID {
			continue
		}
		if !match(recipe) {
			continue
		}
		if len(page) == size {
			return page, true
		}
		page = append(page, recipe)
	}
	return page, false
}

func splitRecommendations(snippets []*frontendapi.RecipeSnippet, count int) ([]*frontendapi.RecipeSnippet, []*frontendapi.RecipeSnippet) {
	if count > len(snippets) {
		count = len(snippets)
	}
	if count <= 0 {
		return snippets, nil
	}

	recommendedIndexes := make([]bool, len(snippets))
	recommendations := make([]*frontendapi.RecipeSnippet, 0, count)
	for _, idx := range rand.Perm(len(snippets))[:count] { //nolint:gosec
		recommendedIndexes[idx] = true
		recommendations = append(recommendations, snippets[idx])
	}

	recipes := make([]*frontendapi.RecipeSnippet, 0, len(snippets)-count)
	for idx, snippet := range snippets {
		if !recommendedIndexes[idx] {
			recipes = append(recipes, snippet)
		}
	}

	return recipes, recommendations
}

func (h *Handler) searchRecipes(ctx context.Context, req *frontendapi.ListRecipesRequest) (*frontendapi.ListRecipesResponse, error) {
	lang := i18n.UserLanguage(ctx)
	response := h.search.Search(ctx, &discoveryenginepb.SearchRequest{
		ServingConfig: h.searchEngine + "/servingConfigs/default_search",
		Query:         req.GetQuery(),
		QueryExpansionSpec: &discoveryenginepb.SearchRequest_QueryExpansionSpec{
			Condition: discoveryenginepb.SearchRequest_QueryExpansionSpec_AUTO,
		},
		PageSize:  5,
		PageToken: req.GetPagination().GetLastId(),
	})
	snippets := make([]*frontendapi.RecipeSnippet, 0, 5)
	for result, err := range response.All() {
		if err != nil {
			return nil, fmt.Errorf("listrecipes: searching recipes: %w", err)
		}
		data := result.GetDocument().GetStructData()
		if data == nil {
			slog.WarnContext(ctx, "listrecipes: search result has no struct data", "result", result)
			continue
		}
		content := data.GetFields()["content"].GetStructValue()
		if data.GetFields()["languageCode"].GetStringValue() != lang {
			if lc, ok := data.GetFields()["localizedContent"].GetStructValue().GetFields()[lang]; ok {
				content = lc.GetStructValue()
			}
		}
		id := data.GetFields()["id"].GetStringValue()
		title := content.GetFields()["title"].GetStringValue()
		imageURL := data.GetFields()["imageUrl"].GetStringValue()
		var summaryBuilder strings.Builder
		for _, ingredient := range content.GetFields()["ingredients"].GetListValue().GetValues() {
			name := ingredient.GetStructValue().GetFields()["name"].GetStringValue()
			summaryBuilder.WriteString(name)
			summaryBuilder.WriteString("・")
		}
		summary := summaryBuilder.String()
		if len(summary) > 0 {
			summary = summary[:len(summary)-len("・")]
		}
		snippets = append(snippets, &frontendapi.RecipeSnippet{
			Id:       id,
			Title:    title,
			Summary:  summary,
			ImageUrl: imageURL,
		})

		if response.PageInfo().Remaining() == 0 {
			break
		}
	}

	return &frontendapi.ListRecipesResponse{
		Recipes: snippets,
		Pagination: &frontendapi.Pagination{
			LastId: response.PageInfo().Token,
		},
	}, nil
}
