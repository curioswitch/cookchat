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
