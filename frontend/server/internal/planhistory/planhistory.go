// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

// Package planhistory looks up what a user has recently planned to cook so that
// new plans can avoid repeating it.
package planhistory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

// window is how far back plans are considered recent.
const window = 2 * 7 * 24 * time.Hour

// maxInValues is the maximum number of values Firestore accepts in an "in" filter.
const maxInValues = 30

// Recipe is a recipe from a recent plan.
type Recipe struct {
	// ID is the ID of the recipe.
	ID string `json:"id"`
	// Title is the title of the recipe.
	Title string `json:"title"`
}

// RecentRecipes returns the recipes in the user's plans scheduled within the last two
// weeks or later, including upcoming ones, without duplicates.
func RecentRecipes(ctx context.Context, store *firestore.Client, userID string, now time.Time) ([]Recipe, error) {
	plansCol := store.Collection("users").Doc(userID).Collection("plans")
	iter := plansCol.Query.WhereEntity(firestore.PropertyFilter{
		Path:     "scheduledAt",
		Operator: ">=",
		Value:    now.Add(-window),
	}).Documents(ctx)
	defer iter.Stop()

	var plans []cookchatdb.Plan
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("planhistory: fetching plan: %w", err)
		}

		var plan cookchatdb.Plan
		if err := doc.DataTo(&plan); err != nil {
			return nil, fmt.Errorf("planhistory: decoding plan: %w", err)
		}
		plans = append(plans, plan)
	}

	var recipes []Recipe
	recipesCol := store.Collection("recipes")
	for batch := range slices.Chunk(recipeIDs(plans), maxInValues) {
		iter := recipesCol.Query.WhereEntity(firestore.PropertyFilter{
			Path:     "id",
			Operator: "in",
			Value:    batch,
		}).Documents(ctx)
		for {
			doc, err := iter.Next()
			if errors.Is(err, iterator.Done) {
				break
			}
			if err != nil {
				iter.Stop()
				return nil, fmt.Errorf("planhistory: fetching recipe: %w", err)
			}
			var recipe cookchatdb.Recipe
			if err := doc.DataTo(&recipe); err != nil {
				iter.Stop()
				return nil, fmt.Errorf("planhistory: decoding recipe: %w", err)
			}
			recipes = append(recipes, Recipe{ID: recipe.ID, Title: recipe.Content.Title})
		}
		iter.Stop()
	}

	return recipes, nil
}

// recipeIDs returns the distinct recipe IDs in plans, in order of first appearance.
func recipeIDs(plans []cookchatdb.Plan) []string {
	seen := make(map[string]struct{})
	var ids []string
	for _, plan := range plans {
		for _, id := range plan.Recipes {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}
