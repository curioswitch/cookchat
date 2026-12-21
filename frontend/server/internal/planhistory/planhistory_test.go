// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package planhistory

import (
	"slices"
	"testing"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

func TestRecipeIDs(t *testing.T) {
	t.Parallel()

	got := recipeIDs([]cookchatdb.Plan{
		{Recipes: []string{"a", "b", "c"}},
		{},
		{Recipes: []string{"b", "d", "a"}},
	})
	if want := []string{"a", "b", "c", "d"}; !slices.Equal(got, want) {
		t.Errorf("recipeIDs() = %v, want %v", got, want)
	}

	if got := recipeIDs(nil); len(got) != 0 {
		t.Errorf("recipeIDs(nil) = %v, want empty", got)
	}
}
