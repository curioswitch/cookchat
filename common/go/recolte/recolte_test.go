// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package recolte

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const listHTML = `<html><body>
<p>2件</p>
<article class="c-article_box tags_target"><figure><a href="https://recolte-jp.com/recipe/101/"><img src="a.jpg"></a></figure>
<div class="c-article_cont"><h3 class="c-article_ttl"> <a href="https://recolte-jp.com/recipe/101/"> テストポタージュ </a></h3></div></article>
<article class="c-article_box"><h3 class="c-article_ttl"><a href="https://recolte-jp.com/recipe/102/">テスト豆乳</a></h3></article>
<article class="c-article_box"><h3 class="c-article_ttl"><a href="https://recolte-jp.com/recipe/101/">重複</a></h3></article>
<article class="c-article_box"><h3 class="c-article_ttl"><a href="https://recolte-jp.com/article/new-products/9/">特集記事</a></h3></article>
</body></html>`

func recipeHTML(product string) string {
	return `<html><body><article>
<h1 class="c-single_ttl">テストポタージュ</h1><h2 class="c-single_lead">シンプルな味付け。</h2>
<h3 class="c-item_ttl">使用製品</h3><p class="c-item_name">` + product + `</p>
<div class="p-recipes_box"><h3 class="p-recipes_ttl">材料　約2人分</h3><ul class="p-recipes_list">
<li><label><input type="checkbox"><div class="p-recipes_check_cont"><div class="p-recipes_check_txt"><p>牛乳…200ml</p></div></div></label></li>
<li><label><div class="p-recipes_check_cont"><div class="p-recipes_check_txt"><p>塩…小さじ1/2</p></div></div></label></li>
</ul></div>
<div class="p-recipes_box"><h3 class="p-recipes_ttl">材料を入れる順番</h3><ul class="p-recipes_list">
<li><label><div class="p-recipes_check_cont"><div class="p-recipes_check_txt"><p>液体から入れてください</p><p><img src="x.jpg" alt="写真"><noscript><img src="x.jpg" alt="写真"></noscript></p></div></div></label></li>
</ul></div>
<div class="p-recipes_box"><h3 class="p-recipes_ttl">トッピング</h3><ul class="p-recipes_list">
<li><label><div class="p-recipes_check_cont"><div class="p-recipes_check_txt"><p>ピンクペッパー</p></div></div></label></li>
</ul></div>
<div class="p-recipes_box"><h3 class="p-recipes_ttl">作り方</h3><ul class="p-recipes_list">
<li><label><div class="p-recipes_check_cont"><p class="p-recipes_check_num">1</p><p class="p-recipes_check_txt">材料を材料表の順に入れる。</p></div></label></li>
<li><label><div class="p-recipes_check_cont"><p class="p-recipes_check_num">2</p><p class="p-recipes_check_txt">【SELECT】ボタンを押し、【POTAGE&amp;PASTE】モードを選ぶ。<br /> ＊できあがったら器に注ぐ。</p></div></label></li>
</ul></div>
</article>
<article class="c-article_box"><h3 class="c-article_ttl"><a href="https://recolte-jp.com/recipe/999/">関連レシピ</a></h3></article>
</body></html>`
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := NewClient(srv.Client())
	c.baseURL = srv.URL
	return c
}

func TestList(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/" || q.Get("item") != "23768" || q.Get("post_type") != "recipe" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, listHTML)
	})
	now := time.Now()
	c.now = func() time.Time { return now }

	for range 2 {
		got, err := c.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != (Summary{ID: "101", Title: "テストポタージュ"}) || got[1] != (Summary{ID: "102", Title: "テスト豆乳"}) {
			t.Errorf("List() = %+v", got)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("made %d requests within the cache lifetime, want 1", n)
	}

	now = now.Add(listTTL + time.Minute)
	if _, err := c.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("made %d requests after the cache expired, want 2", n)
	}
}

func TestListEmpty(t *testing.T) {
	t.Parallel()

	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html><body>0件</body></html>")
	})
	if _, err := c.List(t.Context()); err == nil {
		t.Error("List() succeeded with no recipes, want an error")
	}
}

func TestRecipe(t *testing.T) {
	t.Parallel()

	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/recipe/101/" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, recipeHTML("自動調理ポット"))
	})

	got, err := c.Recipe(t.Context(), "101")
	if err != nil {
		t.Fatal(err)
	}

	if got.Title != "テストポタージュ" || got.Description != "シンプルな味付け。" || got.ServingSize != "約2人分" {
		t.Errorf("title, description, serving size = %q, %q, %q", got.Title, got.Description, got.ServingSize)
	}
	if got.SourceURL != "https://recolte-jp.com/recipe/101/" {
		t.Errorf("source URL = %q", got.SourceURL)
	}
	if len(got.Ingredients) != 2 || got.Ingredients[0].Name != "牛乳" || got.Ingredients[0].Quantity != "200ml" ||
		got.Ingredients[1].Name != "塩" || got.Ingredients[1].Quantity != "小さじ1/2" {
		t.Errorf("ingredients = %+v", got.Ingredients)
	}
	if len(got.AdditionalIngredients) != 1 || got.AdditionalIngredients[0].Title != "トッピング" ||
		len(got.AdditionalIngredients[0].Ingredients) != 1 || got.AdditionalIngredients[0].Ingredients[0].Name != "ピンクペッパー" ||
		got.AdditionalIngredients[0].Ingredients[0].Quantity != "" {
		t.Errorf("additional ingredients = %+v", got.AdditionalIngredients)
	}
	if got.Notes != "材料を入れる順番：液体から入れてください" {
		t.Errorf("notes = %q", got.Notes)
	}

	wantSteps := []string{
		"材料を材料表の順に入れる。",
		"【SELECT】ボタンを押し、【POTAGE&PASTE】モードを選ぶ。 ＊できあがったら器に注ぐ。",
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
		id     string
		status int
		body   string
		want   string
	}{
		{name: "invalid id", id: "../admin", status: http.StatusOK, body: recipeHTML("自動調理ポット"), want: "invalid recipe ID"},
		{name: "not found", id: "1", status: http.StatusNotFound, body: "not found", want: "unexpected status 404"},
		{name: "other product", id: "1", status: http.StatusOK, body: recipeHTML("エアーオーブン"), want: "is not for the"},
		{name: "not a recipe", id: "1", status: http.StatusOK, body: `<p class="c-item_name">自動調理ポット</p>`, want: "missing a title, ingredients, or steps"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			if _, err := c.Recipe(t.Context(), tc.id); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Recipe() error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRecipeServingSizeHeading(t *testing.T) {
	t.Parallel()

	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Replace(recipeHTML("自動調理ポット"), "材料　約2人分", "作りやすい分量", 1))
	})

	got, err := c.Recipe(t.Context(), "101")
	if err != nil {
		t.Fatal(err)
	}
	if got.ServingSize != "作りやすい分量" || len(got.Ingredients) != 2 || got.Ingredients[0].Name != "牛乳" {
		t.Errorf("serving size, ingredients = %q, %+v", got.ServingSize, got.Ingredients)
	}
	if len(got.AdditionalIngredients) != 1 || got.AdditionalIngredients[0].Title != "トッピング" {
		t.Errorf("additional ingredients = %+v", got.AdditionalIngredients)
	}
}

func TestTitle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		title string
		want  string
	}{
		{title: "基本のコーンポタージュ", want: "【レコルト自動調理ポット】基本のコーンポタージュ"},
		{title: "【自動調理ポット】ガスパチョ", want: "【レコルト自動調理ポット】ガスパチョ"},
		{title: "【レコルト自動調理ポット】ガスパチョ", want: "【レコルト自動調理ポット】ガスパチョ"},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()

			if got := Title(tc.title); got != tc.want {
				t.Errorf("Title(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}
