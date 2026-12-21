// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package recipegen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/genai"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

const retellApplianceRecipePrompt = `Read the provided recipe, which is for a specific kitchen appliance, and return the same recipe
with the recipe description, the step descriptions, and the notes retold by you in Japanese. Do not copy these as-is, but retell
them in your own words. It must be the same recipe conceptually, with the same steps in the same order.

Every appliance operation must stay exactly as written: button names, mode and menu names including their brackets such as
【POTAGE&PASTE】, the order in which ingredients are added, and all quantities, times, and temperatures. Do not add steps,
tips, or ingredients that are not in the input. Return all other fields as-is from the input.
`

// RetellApplianceRecipe has the model retell the description, steps, and notes of a
// recipe taken from an appliance manufacturer's site, as the crawler does for other
// sites. Everything else, including ingredients and quantities, is kept from the original.
func RetellApplianceRecipe(ctx context.Context, genAI *genai.Client, original *cookchatdb.RecipeContent) (*cookchatdb.RecipeContent, error) {
	originalJSON, err := json.Marshal(original)
	if err != nil {
		return nil, fmt.Errorf("recipegen: marshalling recipe to retell: %w", err)
	}
	res, err := genAI.Models.GenerateContent(ctx, "gemini-4-hydrogen", genai.Text(string(originalJSON)), &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(retellApplianceRecipePrompt, genai.RoleModel),
		ResponseMIMEType:  "application/json",
		ResponseSchema:    cookchatdb.RecipeContentSchema,
	})
	if err != nil {
		return nil, fmt.Errorf("recipegen: retelling recipe: %w", err)
	}
	var retold cookchatdb.RecipeContent
	if err := json.Unmarshal([]byte(res.Text()), &retold); err != nil {
		return nil, fmt.Errorf("recipegen: unmarshalling retold recipe: %w", err)
	}
	return mergeRetoldRecipe(original, &retold)
}

// mergeRetoldRecipe takes only the retold prose from retold, so that the model cannot
// change the title, ingredients, or number of steps.
func mergeRetoldRecipe(original, retold *cookchatdb.RecipeContent) (*cookchatdb.RecipeContent, error) {
	if len(retold.Steps) != len(original.Steps) {
		return nil, fmt.Errorf("recipegen: retold recipe has %d steps, want %d", len(retold.Steps), len(original.Steps))
	}
	merged := *original
	merged.Steps = make([]cookchatdb.RecipeStep, len(original.Steps))
	for i, step := range retold.Steps {
		description := strings.TrimSpace(step.Description)
		if description == "" {
			return nil, fmt.Errorf("recipegen: retold recipe has an empty step %d", i)
		}
		merged.Steps[i] = cookchatdb.RecipeStep{Description: description, ImageURL: original.Steps[i].ImageURL}
	}
	if description := strings.TrimSpace(retold.Description); description != "" {
		merged.Description = description
	}
	if original.Notes != "" && strings.TrimSpace(retold.Notes) != "" {
		merged.Notes = strings.TrimSpace(retold.Notes)
	}
	return &merged, nil
}
