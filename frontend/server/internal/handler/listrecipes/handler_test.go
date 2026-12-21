// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package listrecipes

import (
	"fmt"
	"strings"
	"testing"

	"github.com/curioswitch/cookchat/common/cookchatdb"
	frontendapi "github.com/curioswitch/cookchat/frontend/api/go"
)

func TestSplitRecommendations(t *testing.T) {
	snippets := make([]*frontendapi.RecipeSnippet, 10)
	for i := range snippets {
		snippets[i] = &frontendapi.RecipeSnippet{Id: fmt.Sprintf("recipe-%02d", i)}
	}

	recipes, recommendations := splitRecommendations(snippets, 4)
	if got, want := len(recipes), 6; got != want {
		t.Fatalf("len(recipes) = %d, want %d", got, want)
	}
	if got, want := len(recommendations), 4; got != want {
		t.Fatalf("len(recommendations) = %d, want %d", got, want)
	}

	seen := make(map[string]bool, len(snippets))
	for _, recipe := range recommendations {
		if seen[recipe.GetId()] {
			t.Fatalf("duplicate recommendation %q", recipe.GetId())
		}
		seen[recipe.GetId()] = true
	}

	lastRecipeID := ""
	for _, recipe := range recipes {
		if seen[recipe.GetId()] {
			t.Fatalf("recipe %q was also recommended", recipe.GetId())
		}
		if recipe.GetId() < lastRecipeID {
			t.Fatalf("recipes are not in source order: %q before %q", lastRecipeID, recipe.GetId())
		}
		lastRecipeID = recipe.GetId()
		seen[recipe.GetId()] = true
	}

	if got, want := len(seen), len(snippets); got != want {
		t.Fatalf("partition contained %d recipes, want %d", got, want)
	}
}

func TestSplitRecommendationsUsesAllAvailableRecipes(t *testing.T) {
	snippets := []*frontendapi.RecipeSnippet{
		{Id: "one"},
		{Id: "two"},
	}

	recipes, recommendations := splitRecommendations(snippets, 4)
	if len(recipes) != 0 {
		t.Fatalf("len(recipes) = %d, want 0", len(recipes))
	}
	if got, want := len(recommendations), len(snippets); got != want {
		t.Fatalf("len(recommendations) = %d, want %d", got, want)
	}
}

func TestApplianceSources(t *testing.T) {
	if got := applianceSources(frontendapi.RecipeAppliance_RECIPE_APPLIANCE_UNSPECIFIED); len(got) != 0 {
		t.Errorf("sources without an appliance = %v, want none", got)
	}
	hotcook := applianceSources(frontendapi.RecipeAppliance_RECIPE_APPLIANCE_HOTCOOK)
	if len(hotcook) != 2 || hotcook[0] != cookchatdb.RecipeSourceHotcook || hotcook[1] != cookchatdb.RecipeSourceTarosuke {
		t.Errorf("Hot Cook sources = %v", hotcook)
	}
	recolte := applianceSources(frontendapi.RecipeAppliance_RECIPE_APPLIANCE_RECOLTE)
	if len(recolte) != 1 || recolte[0] != cookchatdb.RecipeSourceRecolte {
		t.Errorf("récolte sources = %v", recolte)
	}
}

func TestMatchesTerms(t *testing.T) {
	recipe := &cookchatdb.Recipe{
		Content: cookchatdb.RecipeContent{
			Title:       "【ホットクック】チキンと野菜のカレー",
			Description: "無水で作るカレー",
			Ingredients: []cookchatdb.RecipeIngredient{{Name: "鶏もも肉"}},
			AdditionalIngredients: []cookchatdb.IngredientSection{
				{Title: "A", Ingredients: []cookchatdb.RecipeIngredient{{Name: "トマト"}}},
			},
		},
		LocalizedContent: map[string]*cookchatdb.RecipeContent{
			"en": {Title: "Chicken and Vegetable Curry", Ingredients: []cookchatdb.RecipeIngredient{{Name: "Chicken thigh"}}},
		},
	}

	tests := []struct {
		name  string
		lng   string
		terms []string
		want  bool
	}{
		{name: "no terms", lng: "ja", want: true},
		{name: "title", lng: "ja", terms: []string{"カレー"}, want: true},
		{name: "ingredient", lng: "ja", terms: []string{"鶏もも肉"}, want: true},
		{name: "section ingredient", lng: "ja", terms: []string{"トマト"}, want: true},
		{name: "all terms needed", lng: "ja", terms: []string{"カレー", "豚肉"}, want: false},
		{name: "localized, lower case", lng: "en", terms: []string{"chicken", "curry"}, want: true},
		{name: "other language not searched", lng: "ja", terms: []string{"curry"}, want: false},
		{name: "no match", lng: "ja", terms: []string{"サラダ"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesTerms(recipe, tc.lng, tc.terms); got != tc.want {
				t.Errorf("matchesTerms(%v) = %v, want %v", tc.terms, got, tc.want)
			}
		})
	}
}

func TestPageAfter(t *testing.T) {
	recipes := make([]*cookchatdb.Recipe, 7)
	for i := range recipes {
		recipes[i] = &cookchatdb.Recipe{ID: fmt.Sprintf("r%d", i)}
	}
	all := func(*cookchatdb.Recipe) bool { return true }
	ids := func(page []*cookchatdb.Recipe) string {
		var sb strings.Builder
		for _, r := range page {
			sb.WriteString(r.ID + " ")
		}
		return sb.String()
	}

	page, more := pageAfter(recipes, "", 3, all)
	if got := ids(page); got != "r0 r1 r2 " || !more {
		t.Errorf("first page = %q, more = %v", got, more)
	}
	page, more = pageAfter(recipes, "r2", 3, all)
	if got := ids(page); got != "r3 r4 r5 " || !more {
		t.Errorf("second page = %q, more = %v", got, more)
	}
	page, more = pageAfter(recipes, "r5", 3, all)
	if got := ids(page); got != "r6 " || more {
		t.Errorf("last page = %q, more = %v", got, more)
	}
	page, more = pageAfter(recipes, "r3", 3, all)
	if got := ids(page); got != "r4 r5 r6 " || more {
		t.Errorf("exactly full last page = %q, more = %v", got, more)
	}

	even := func(r *cookchatdb.Recipe) bool { return (r.ID[1]-'0')%2 == 0 }
	page, more = pageAfter(recipes, "", 3, even)
	if got := ids(page); got != "r0 r2 r4 " || !more {
		t.Errorf("filtered page = %q, more = %v", got, more)
	}
	page, more = pageAfter(recipes, "", 3, func(*cookchatdb.Recipe) bool { return false })
	if len(page) != 0 || more {
		t.Errorf("page with no matches = %q, more = %v", ids(page), more)
	}
}
