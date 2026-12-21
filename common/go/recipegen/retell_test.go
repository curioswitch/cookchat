// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package recipegen

import (
	"testing"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

func TestMergeRetoldRecipe(t *testing.T) {
	t.Parallel()

	original := &cookchatdb.RecipeContent{
		SourceURL:   "https://recolte-jp.com/recipe/1/",
		Title:       "コーンポタージュ",
		Description: "元の説明",
		Ingredients: []cookchatdb.RecipeIngredient{{Name: "牛乳", Quantity: "200ml"}},
		Steps:       []cookchatdb.RecipeStep{{Description: "元の手順1"}, {Description: "元の手順2"}},
		Notes:       "元のメモ",
		ServingSize: "約2人分",
	}

	got, err := mergeRetoldRecipe(original, &cookchatdb.RecipeContent{
		Title:       "勝手に変えたタイトル",
		Description: " 新しい説明 ",
		Ingredients: []cookchatdb.RecipeIngredient{{Name: "牛乳", Quantity: "500ml"}},
		Steps:       []cookchatdb.RecipeStep{{Description: "新しい手順1"}, {Description: "新しい手順2"}},
		Notes:       "新しいメモ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "コーンポタージュ" || got.SourceURL != original.SourceURL || got.ServingSize != "約2人分" ||
		got.Ingredients[0].Quantity != "200ml" {
		t.Errorf("fields that must be kept were changed: %+v", got)
	}
	if got.Description != "新しい説明" || got.Notes != "新しいメモ" || got.Steps[0].Description != "新しい手順1" || got.Steps[1].Description != "新しい手順2" {
		t.Errorf("retold prose was not used: %+v", got)
	}
	if original.Steps[0].Description != "元の手順1" {
		t.Error("original recipe was modified")
	}

	if _, err := mergeRetoldRecipe(original, &cookchatdb.RecipeContent{Steps: []cookchatdb.RecipeStep{{Description: "1つだけ"}}}); err == nil {
		t.Error("expected an error when the number of steps changes")
	}
	if _, err := mergeRetoldRecipe(original, &cookchatdb.RecipeContent{Steps: []cookchatdb.RecipeStep{{Description: "a"}, {Description: " "}}}); err == nil {
		t.Error("expected an error for an empty step")
	}
}
