// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package main

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"google.golang.org/genai"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

func TestLimitPerSource(t *testing.T) {
	t.Parallel()

	candidates := []candidate{
		{source: cookchatdb.RecipeSourceHotcook, id: "R1"},
		{source: cookchatdb.RecipeSourceHotcook, id: "R2"},
		{source: cookchatdb.RecipeSourceHotcook, id: "R3"},
		{source: cookchatdb.RecipeSourceRecolte, id: "1"},
	}

	if got := limitPerSource(candidates, 0); len(got) != 4 {
		t.Errorf("limitPerSource(0) kept %d candidates, want 4", len(got))
	}
	got := limitPerSource(candidates, 2)
	if len(got) != 3 || got[0].id != "R1" || got[1].id != "R2" || got[2].id != "1" {
		t.Errorf("limitPerSource(2) = %+v", got)
	}
}

func TestDocID(t *testing.T) {
	t.Parallel()

	// These must match the document IDs chat plan saves recipes under so that both share them.
	if got, want := (candidate{source: cookchatdb.RecipeSourceHotcook, id: "R4007"}).docID(), "hotcook-R4007"; got != want {
		t.Errorf("docID() = %q, want %q", got, want)
	}
	if got, want := (candidate{source: cookchatdb.RecipeSourceRecolte, id: "23703"}).docID(), "recolte-23703"; got != want {
		t.Errorf("docID() = %q, want %q", got, want)
	}
}

func TestIsRetryable(t *testing.T) {
	t.Parallel()

	if !isRetryable(fmt.Errorf("wrapped: %w", genai.APIError{Code: http.StatusTooManyRequests})) {
		t.Error("rate limit errors should be retried")
	}
	if isRetryable(genai.APIError{Code: http.StatusBadRequest}) {
		t.Error("bad requests should not be retried")
	}
	if isRetryable(errors.New("other")) {
		t.Error("other errors should not be retried")
	}
}
