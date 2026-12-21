// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package chatplan

import (
	"testing"

	"github.com/curioswitch/cookchat/common/cookchatdb"
)

func TestKyounoRyouriRecipeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://www.kyounoryouri.jp/recipe/21486_コクうま肉じゃが.html", want: "21486"},
		{url: "https://www.kyounoryouri.jp/recipe/602981_%E5%B0%8F%E6%9D%BE%E8%8F%9C.html", want: "602981"},
		{url: "https://www.kyounoryouri.jp/recipe/21486", want: "21486"},
		{url: "https://www.kyounoryouri.jp/recipe/", want: ""},
		{url: "https://www.kyounoryouri.jp/recipe/ranking", want: ""},
		{url: "https://www.kyounoryouri.jp/", want: ""},
		{url: "https://www.orangepage.net/news-daily/35901", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			if got := kyounoRyouriRecipeID(tc.url); got != tc.want {
				t.Errorf("kyounoRyouriRecipeID(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestSirogohanRecipeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://www.sirogohan.com/recipe/butabaradaikon/", want: "butabaradaikon"},
		{url: "https://www.sirogohan.com/recipe/chickensaute", want: "chickensaute"},
		{url: "https://www.sirogohan.com/recipe/", want: ""},
		{url: "https://www.sirogohan.com/recipe/index/keyword:卵", want: ""},
		{url: "https://www.sirogohan.com/recipe/Bad Slug/", want: ""},
		{url: "https://www.sirogohan.com/", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			if got := sirogohanRecipeID(tc.url); got != tc.want {
				t.Errorf("sirogohanRecipeID(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestHotcookRecipeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R4007", want: "R4007"},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW24G/R100000000011", want: "R100000000011"},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R4007/", want: "R4007"},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R4007?ref=x", want: "R4007"},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/R4001", want: "R4001"},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E", want: ""},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R", want: ""},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/pages/option_mtcook", want: ""},
		{url: "https://cocoroplus.jp.sharp/kitchen/recipe/", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			if got := hotcookRecipeID(tc.url); got != tc.want {
				t.Errorf("hotcookRecipeID(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestMentionsHotcook(t *testing.T) {
	t.Parallel()

	user := func(content string) cookchatdb.ChatMessage {
		return cookchatdb.ChatMessage{Role: cookchatdb.ChatRoleUser, Content: content}
	}
	assistant := func(content string) cookchatdb.ChatMessage {
		return cookchatdb.ChatMessage{Role: cookchatdb.ChatRoleAssistant, Content: content}
	}

	tests := []struct {
		name     string
		messages []cookchatdb.ChatMessage
		want     bool
	}{
		{name: "empty"},
		{name: "not mentioned", messages: []cookchatdb.ChatMessage{user("3日分お願いします")}},
		{name: "japanese", messages: []cookchatdb.ChatMessage{user("ホットクックのレシピを入れてください")}, want: true},
		{name: "english", messages: []cookchatdb.ChatMessage{user("Please include Hot Cook recipes")}, want: true},
		{name: "earlier message", messages: []cookchatdb.ChatMessage{user("HotCookで"), assistant("はい"), user("3日分")}, want: true},
		{name: "assistant only", messages: []cookchatdb.ChatMessage{user("3日分"), assistant("ホットクックは使いますか")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := mentionsHotcook(tc.messages); got != tc.want {
				t.Errorf("mentionsHotcook() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHotcookTitle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		title string
		want  string
	}{
		{title: "チキンと野菜のカレー（無水カレー）", want: "【ホットクック】チキンと野菜のカレー（無水カレー）"},
		{title: "[1人分]きんぴら(もっとクック専用)", want: "【ホットクック】[1人分]きんぴら(もっとクック専用)"},
		{title: "【ホットクック】おでん", want: "【ホットクック】おでん"},
		{title: "ホットクックで作る肉じゃが", want: "ホットクックで作る肉じゃが"},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()

			if got := hotcookTitle(tc.title); got != tc.want {
				t.Errorf("hotcookTitle(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

func TestTarosukeRecipeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://tarosuke.jp/hotcook-balsamic-chicken/", want: "hotcook-balsamic-chicken"},
		{url: "https://tarosuke.jp/cham-sauce", want: "cham-sauce"},
		{url: "https://tarosuke.jp/hotcook-daigakuimo/?utm_source=x#toc1", want: "hotcook-daigakuimo"},
		{url: "https://tarosuke.jp/", want: ""},
		{url: "https://tarosuke.jp/about/", want: ""},
		{url: "https://tarosuke.jp/category/recipe/main/", want: ""},
		{url: "https://tarosuke.jp/wp-content/uploads/a.jpg", want: ""},
		{url: "https://example.com/hotcook-balsamic-chicken/", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			if got := tarosukeRecipeID(tc.url); got != tc.want {
				t.Errorf("tarosukeRecipeID(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestRecolteRecipeID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://recolte-jp.com/recipe/23703/", want: "23703"},
		{url: "https://recolte-jp.com/recipe/23703", want: "23703"},
		{url: "https://recolte-jp.com/recipe/23703/?utm_source=x", want: "23703"},
		{url: "https://recolte-jp.com/recipe/", want: ""},
		{url: "https://recolte-jp.com/recipe/23703/extra/", want: ""},
		{url: "https://recolte-jp.com/products/auto-cooking-pot/", want: ""},
		{url: "https://example.com/recipe/23703/", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			if got := recolteRecipeID(tc.url); got != tc.want {
				t.Errorf("recolteRecipeID(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestMentionsRecolte(t *testing.T) {
	t.Parallel()

	user := func(content string) cookchatdb.ChatMessage {
		return cookchatdb.ChatMessage{Role: cookchatdb.ChatRoleUser, Content: content}
	}
	tests := []struct {
		name     string
		messages []cookchatdb.ChatMessage
		want     bool
	}{
		{name: "not mentioned", messages: []cookchatdb.ChatMessage{user("ホットクックのレシピを入れてください")}},
		{name: "product name", messages: []cookchatdb.ChatMessage{user("自動調理ポットのレシピを入れてください")}, want: true},
		{name: "brand", messages: []cookchatdb.ChatMessage{user("レコルトで作れるスープ")}, want: true},
		{name: "english", messages: []cookchatdb.ChatMessage{user("Use my Recolte pot")}, want: true},
		{name: "assistant only", messages: []cookchatdb.ChatMessage{{Role: cookchatdb.ChatRoleAssistant, Content: "レコルトは使いますか"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := mentionsRecolte(tc.messages); got != tc.want {
				t.Errorf("mentionsRecolte() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApplianceTitle(t *testing.T) {
	t.Parallel()

	if got, want := applianceTitle("自動調理ポット", "基本のコーンポタージュ"), "【自動調理ポット】基本のコーンポタージュ"; got != want {
		t.Errorf("applianceTitle() = %q, want %q", got, want)
	}
	if got, want := applianceTitle("自動調理ポット", "自動調理ポットで作る豆乳"), "自動調理ポットで作る豆乳"; got != want {
		t.Errorf("applianceTitle() = %q, want %q", got, want)
	}
}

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

func TestRecolteTitle(t *testing.T) {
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

			if got := recolteTitle(tc.title); got != tc.want {
				t.Errorf("recolteTitle(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}
