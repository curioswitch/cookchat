// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package hotcook

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const detailJSON = `{
  "name": "テストカレー",
  "cookingTime": "65分",
  "quantity": "材料：4人分",
  "materials": [
    {"name": "トマト(角切り)", "group": null, "quantity": "3個(450g)"},
    {"name": "しょうゆ", "group": "A", "quantity": "大さじ1"},
    {"name": "水", "group": null, "quantity": null},
    {"name": "みりん", "group": "A", "quantity": "大さじ2"}
  ],
  "material_appendices": ["＊2～4人分まで自動でできます。", " "],
  "methods": [
    {"orderNumber": 2, "text": "内鍋に材料を入れ、本体にセットする。", "type": {"type": "text"}},
    {"orderNumber": 2, "text": "メニューを選ぶ#→#メニュー番号で探す#→#【No.007】#→#スタート", "type": {"type": "text.A"}},
    {"orderNumber": 2, "text": "(加熱前)", "type": {"type": "text"}},
    {"orderNumber": 2, "text": "", "imageFileNames": ["a.jpg"], "type": {"type": "image"}},
    {"orderNumber": 2, "text": "\u200b \u200b", "type": {"type": "text.K"}},
    {"orderNumber": 2, "text": "https://example.com/", "type": {"type": "image/url"}},
    {"orderNumber": 1, "text": "まぜ技ユニットを本体にセットする。", "type": {"type": "text"}},
    {"orderNumber": 3, "text": null, "type": {"type": "text"}}
  ],
  "menuNum": "7"
}`

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := NewClient(srv.Client())
	c.baseURL = srv.URL
	return c
}

func TestRecipe(t *testing.T) {
	t.Parallel()

	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/recipe/R4007/KN-HW16E" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, detailJSON)
	})

	got, err := c.Recipe(t.Context(), "KN-HW16E", "R4007")
	if err != nil {
		t.Fatal(err)
	}

	if got.Title != "テストカレー" || got.ServingSize != "4人分" {
		t.Errorf("title, serving size = %q, %q", got.Title, got.ServingSize)
	}
	if got.SourceURL != "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R4007" {
		t.Errorf("source URL = %q", got.SourceURL)
	}
	if got.Notes != "調理時間：65分\n＊2～4人分まで自動でできます。" {
		t.Errorf("notes = %q", got.Notes)
	}

	if len(got.Ingredients) != 2 || got.Ingredients[0].Name != "トマト(角切り)" || got.Ingredients[0].Quantity != "3個(450g)" ||
		got.Ingredients[1].Name != "水" || got.Ingredients[1].Quantity != "" {
		t.Errorf("ingredients = %+v", got.Ingredients)
	}
	if len(got.AdditionalIngredients) != 1 || got.AdditionalIngredients[0].Title != "A" ||
		len(got.AdditionalIngredients[0].Ingredients) != 2 || got.AdditionalIngredients[0].Ingredients[1].Name != "みりん" {
		t.Errorf("additional ingredients = %+v", got.AdditionalIngredients)
	}

	wantSteps := []string{
		"まぜ技ユニットを本体にセットする。",
		"内鍋に材料を入れ、本体にセットする。 メニューを選ぶ → メニュー番号で探す → 【No.007】 → スタート",
	}
	if len(got.Steps) != len(wantSteps) {
		t.Fatalf("steps = %+v, want %d steps", got.Steps, len(wantSteps))
	}
	for i, want := range wantSteps {
		if got.Steps[i].Description != want {
			t.Errorf("step %d = %q, want %q", i, got.Steps[i].Description, want)
		}
	}
}

func TestRecipeErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "not found", status: http.StatusNotFound, body: "<html>Not Found</html>", want: "unexpected status 404"},
		{name: "not json", status: http.StatusOK, body: "<html></html>", want: "decoding response"},
		{name: "empty recipe", status: http.StatusOK, body: "[]", want: "decoding response"},
		{name: "no steps", status: http.StatusOK, body: `{"name":"a","materials":[{"name":"b"}]}`, want: "missing a title, ingredients, or steps"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			if _, err := c.Recipe(t.Context(), "KN-HW16E", "R1"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Recipe() error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestList(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req searchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost || r.URL.Path != "/recipe/search" ||
			len(req.Models) != 1 || req.Models[0] != "KN-HW16E" || req.Search != "" || req.Limit < 1000 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"total": 3, "recipes": [
			{"code": "R4007", "title": "無水カレー", "hotcook": true},
			{"code": "R1", "title": "オーブン料理", "hotcook": false},
			{"code": "R4012", "title": "おでん", "hotcook": true}
		]}`)
	})
	now := time.Now()
	c.now = func() time.Time { return now }

	for range 2 {
		got, err := c.List(t.Context(), "KN-HW16E")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != (Summary{Code: "R4007", Title: "無水カレー"}) || got[1].Code != "R4012" {
			t.Errorf("List() = %+v", got)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("made %d requests within the cache lifetime, want 1", n)
	}

	now = now.Add(listTTL + time.Minute)
	if _, err := c.List(t.Context(), "KN-HW16E"); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("made %d requests after the cache expired, want 2", n)
	}
}

func TestListEmpty(t *testing.T) {
	t.Parallel()

	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"total": 0, "recipes": []}`)
	})
	if _, err := c.List(t.Context(), "KN-XX"); err == nil {
		t.Error("List() succeeded with no recipes, want an error")
	}
}

func TestTitle(t *testing.T) {
	t.Parallel()

	if got, want := Title("チキンと野菜のカレー"), "【ホットクック】チキンと野菜のカレー"; got != want {
		t.Errorf("Title() = %q, want %q", got, want)
	}
	if got, want := Title("ホットクックで作る肉じゃが"), "ホットクックで作る肉じゃが"; got != want {
		t.Errorf("Title() = %q, want %q", got, want)
	}
}
