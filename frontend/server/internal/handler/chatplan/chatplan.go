// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

package chatplan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudtasks "cloud.google.com/go/cloudtasks/apiv2"
	taskspb "cloud.google.com/go/cloudtasks/apiv2/cloudtaskspb"
	discoveryengine "cloud.google.com/go/discoveryengine/apiv1"
	"cloud.google.com/go/firestore"
	"github.com/cenkalti/backoff/v7"
	"github.com/curioswitch/go-usegcp/middleware/firebaseauth"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/iterator"
	"google.golang.org/genai"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/curioswitch/cookchat/common/cookchatdb"
	frontendapi "github.com/curioswitch/cookchat/frontend/api/go"
	"github.com/curioswitch/cookchat/frontend/server/internal/config"
	"github.com/curioswitch/cookchat/frontend/server/internal/hotcook"
	"github.com/curioswitch/cookchat/frontend/server/internal/i18n"
	"github.com/curioswitch/cookchat/frontend/server/internal/llm"
	"github.com/curioswitch/cookchat/frontend/server/internal/planhistory"
	"github.com/curioswitch/cookchat/frontend/server/internal/recolte"
	tasksapi "github.com/curioswitch/cookchat/tasks/api/go"
)

func NewHandler(genAI *genai.Client, store *firestore.Client, search *discoveryengine.SearchClient, tasks *cloudtasks.Client, tasksConfig config.Tasks, filesBucket string) *Handler {
	return &Handler{
		genAI:       genAI,
		store:       store,
		search:      search,
		tasks:       tasks,
		tasksConfig: tasksConfig,
		filesBucket: filesBucket,
		hotcook:     hotcook.NewClient(&http.Client{Timeout: applianceTimeout}),
		recolte:     recolte.NewClient(&http.Client{Timeout: applianceTimeout}),
	}
}

type Handler struct {
	genAI       *genai.Client
	store       *firestore.Client
	search      *discoveryengine.SearchClient
	tasks       *cloudtasks.Client
	tasksConfig config.Tasks
	filesBucket string
	hotcook     *hotcook.Client
	recolte     *recolte.Client
}

const (
	generatedMealPlanPrefix = "GENERATED MEAL PLAN\n"
	partialUpdateInterval   = 500 * time.Millisecond
	applianceTimeout        = 20 * time.Second
)

type chatPlanGeneration struct {
	text string
	urls []string
}

func streamGenerationError(err error, receivedText bool) error {
	err = fmt.Errorf("chatplan: streaming GenerateContent for plan: %w", err)
	var apiErr genai.APIError
	if receivedText || (errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 &&
		apiErr.Code != http.StatusRequestTimeout && apiErr.Code != http.StatusTooManyRequests) {
		// Retrying an invalid request cannot succeed. Retrying after publishing text
		// would replace the answer the user is already reading.
		return backoff.Permanent(err)
	}
	return err
}

func visibleStreamingContent(text string) string {
	normalized := strings.TrimLeft(text, " \t\r\n")
	if strings.HasPrefix(generatedMealPlanPrefix, normalized) || strings.HasPrefix(normalized, generatedMealPlanPrefix) {
		return ""
	}
	return strings.TrimSpace(text)
}

func addResponseURLs(urls map[string]struct{}, res *genai.GenerateContentResponse) {
	if len(res.Candidates) == 0 {
		return
	}
	candidate := res.Candidates[0]
	if cm := candidate.CitationMetadata; cm != nil {
		for _, citation := range cm.Citations {
			if u := citation.URI; u != "" {
				urls[u] = struct{}{}
			}
		}
	}
	if gm := candidate.GroundingMetadata; gm != nil {
		for _, chunk := range gm.GroundingChunks {
			if chunk.Web != nil && chunk.Web.URI != "" {
				urls[chunk.Web.URI] = struct{}{}
			}
		}
	}
}

func (h *Handler) ChatPlan(ctx context.Context, req *frontendapi.ChatPlanRequest) (*frontendapi.ChatPlanResponse, error) {
	userID := firebaseauth.TokenFromContext(ctx).UID

	var uploadedImage *genai.File
	if imageURLs := req.GetImageUrls(); len(imageURLs) == 1 {
		imageBytes, mimeType, err := downloadFirebaseImage(
			ctx,
			imageURLs[0],
			h.filesBucket,
			userID,
		)
		if err != nil {
			return nil, err
		}
		uploadedImage, err = h.genAI.Files.Upload(ctx, bytes.NewReader(imageBytes), &genai.UploadFileConfig{
			MIMEType: mimeType,
		})
		if err != nil {
			return nil, fmt.Errorf("chatplan: uploading attached image to genai: %w", err)
		}
	}

	now := time.Now()

	recent, err := planhistory.RecentRecipes(ctx, h.store, userID, now)
	if err != nil {
		return nil, fmt.Errorf("chatplan: getting recent recipes: %w", err)
	}
	recentRecipes := make([]string, len(recent))
	for i, recipe := range recent {
		recentRecipes[i] = recipe.Title
	}

	userDoc := h.store.Collection("users").Doc(userID)
	var user cookchatdb.User
	doc, err := userDoc.Get(ctx)
	if err == nil {
		if err := doc.DataTo(&user); err != nil {
			return nil, fmt.Errorf("chatplan: deserializing firestore user: %w", err)
		}
	}

	chats := userDoc.Collection("chats")
	var chat cookchatdb.Chat
	if cid := req.GetChatId(); cid != "" {
		doc, err := chats.Doc(cid).Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("chatplan: getting chat document: %w", err)
		}
		if err := doc.DataTo(&chat); err != nil {
			return nil, fmt.Errorf("chatplan: decoding chat document: %w", err)
		}
	} else {
		foundChat := false
		if !req.GetNewChat() {
			lastChat, err := chats.Query.OrderBy("createdAt", firestore.Desc).Limit(1).Documents(ctx).Next()
			if err != nil && !errors.Is(err, iterator.Done) {
				return nil, fmt.Errorf("chatplan: getting last chat document: %w", err)
			}
			if lastChat != nil {
				if err := lastChat.DataTo(&chat); err != nil {
					return nil, fmt.Errorf("chatplan: decoding last chat document: %w", err)
				}
				if chat.PlanID == "" {
					foundChat = true
				}
			}
		}
		if !foundChat {
			cid := chats.NewDoc().ID
			chat = cookchatdb.Chat{
				ID:        cid,
				CreatedAt: now,
			}
			if start := req.GetStartTime(); start != nil {
				chat.Start = start.AsTime()
			}
		}
	}
	chat.UpdatedAt = now
	chat.Messages = append(chat.Messages, cookchatdb.ChatMessage{
		Role:      cookchatdb.ChatRoleUser,
		Content:   req.GetMessage(),
		ImageURLs: req.GetImageUrls(),
	})

	content := make([]*genai.Content, len(chat.Messages))
	for i, message := range chat.Messages {
		role := genai.Role(genai.RoleUser)
		if message.Role == cookchatdb.ChatRoleAssistant {
			role = genai.RoleModel
		}
		parts := []*genai.Part{genai.NewPartFromText(message.Content)}
		if i == len(chat.Messages)-1 && uploadedImage != nil {
			parts = append(parts, genai.NewPartFromURI(uploadedImage.URI, uploadedImage.MIMEType))
		}
		content[i] = genai.NewContentFromParts(parts, role)
	}

	hotcookRecipes := h.hotcookRecipes(ctx, chat.Messages)
	recolteRecipes := h.recolteRecipes(ctx, chat.Messages)

	// Save so if user refreshes during the slow chat call we can continue in a pending state.
	chat.Messages = append(chat.Messages, cookchatdb.ChatMessage{
		Role:      cookchatdb.ChatRoleAssistant,
		CreatedAt: time.Now(),
		Pending:   true,
	})
	if _, err := chats.Doc(chat.ID).Set(ctx, chat); err != nil {
		return nil, fmt.Errorf("chatplan: saving chat document: %w", err)
	}
	ctx = context.WithoutCancel(ctx)

	lastPublishedContent := ""
	lastPublishedAt := time.Time{}
	publishPartial := func(text string) error {
		visible := visibleStreamingContent(text)
		if visible == "" || visible == lastPublishedContent {
			return nil
		}
		now := time.Now()
		if !lastPublishedAt.IsZero() && now.Sub(lastPublishedAt) < partialUpdateInterval {
			return nil
		}
		chat.Messages[len(chat.Messages)-1].Content = visible
		chat.UpdatedAt = now
		if _, err := chats.Doc(chat.ID).Set(ctx, chat); err != nil {
			return fmt.Errorf("chatplan: saving partial chat response: %w", err)
		}
		lastPublishedContent = visible
		lastPublishedAt = now
		return nil
	}

	generation, err := backoff.Retry(ctx, func() (*chatPlanGeneration, error) {
		var text strings.Builder
		urls := make(map[string]struct{})
		receivedText := false
		stream := h.genAI.Models.GenerateContentStream(ctx, "gemini-4-hydrogen", content, &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText(llm.ChatPlanPrompt(strings.Join(recentRecipes, ", "), user.PlanPrompt, hotcookRecipes, recolteRecipes), genai.RoleModel),
			ThinkingConfig: &genai.ThinkingConfig{
				ThinkingLevel: genai.ThinkingLevelLow,
			},
			Tools: []*genai.Tool{
				{
					GoogleSearch: &genai.GoogleSearch{},
				},
			},
		})
		for res, streamErr := range stream {
			if streamErr != nil {
				return nil, streamGenerationError(streamErr, receivedText)
			}
			chunkText := res.Text()
			if chunkText != "" {
				receivedText = true
				text.WriteString(chunkText)
				if err := publishPartial(text.String()); err != nil {
					return nil, backoff.Permanent(err)
				}
			}
			addResponseURLs(urls, res)
		}
		if text.Len() == 0 {
			return nil, errors.New("chatplan: generate ai returned an empty response")
		}
		return &chatPlanGeneration{
			text: text.String(),
			urls: slices.Collect(maps.Keys(urls)),
		}, nil
	})
	if err != nil {
		// Back out with best-effort
		chat.Messages = chat.Messages[:len(chat.Messages)-2]
		if _, err := chats.Doc(chat.ID).Set(ctx, chat); err != nil {
			return nil, fmt.Errorf("chatplan: saving chat document: %w", err)
		}
		return nil, err
	}

	resText := strings.TrimSpace(generation.text)
	if _, resJSON, ok := strings.Cut(resText, generatedMealPlanPrefix); ok {
		var plans [][]cookchatdb.RecipeContent
		if err := json.Unmarshal([]byte(resJSON), &plans); err != nil {
			return nil, fmt.Errorf("chatplan: error deserializing LLM JSON response: %w", err)
		}
		start := chat.Start
		if start.IsZero() {
			start = time.Now()
		}
		for i, planContent := range plans {
			plan, err := h.savePlan(ctx, planContent, start, i)
			if err != nil {
				return nil, err
			}
			planID := plan.ID

			fillPlanReq, err := proto.Marshal(&tasksapi.FillPlanRequest{
				PlanId: planID,
			})
			if err != nil {
				return nil, fmt.Errorf("chatplan: marshaling fill plan request: %w", err)
			}

			fbTok := firebaseauth.RawTokenFromContext(ctx)

			task := &taskspb.CreateTaskRequest{
				Parent: h.tasksConfig.Queue,
				Task: &taskspb.Task{
					MessageType: &taskspb.Task_HttpRequest{
						HttpRequest: &taskspb.HttpRequest{
							HttpMethod: taskspb.HttpMethod_POST,
							Url:        h.tasksConfig.URL + "/tasksapi.TasksService/FillPlan",
							Headers: map[string]string{
								"Content-Type":             "application/proto",
								"Content-Length":           strconv.Itoa(len(fillPlanReq)),
								"X-Original-Authorization": "Bearer " + fbTok,
							},
							Body: fillPlanReq,
							AuthorizationHeader: &taskspb.HttpRequest_OidcToken{
								OidcToken: &taskspb.OidcToken{
									ServiceAccountEmail: h.tasksConfig.Invoker,
								},
							},
						},
					},
				},
			}
			if _, err := h.tasks.CreateTask(ctx, task); err != nil {
				return nil, fmt.Errorf("chatplan: creating task: %w", err)
			}

			if chat.PlanID == "" {
				chat.PlanID = planID
			}
			// TODO: Do something better
			switch i18n.UserLanguage(ctx) {
			case "ja":
				chat.Messages[len(chat.Messages)-1].Content = "あなたの献立を作成しました。"
			default:
				chat.Messages[len(chat.Messages)-1].Content = "Created your meal plan."
			}
			chat.Messages[len(chat.Messages)-1].Pending = false
			if _, err := chats.Doc(chat.ID).Set(ctx, chat); err != nil {
				return nil, fmt.Errorf("chatplan: saving chat plan ID: %w", err)
			}
		}
		return &frontendapi.ChatPlanResponse{
			ChatId: chat.ID,
			PlanId: chat.PlanID,
		}, nil
	}

	chat.Messages[len(chat.Messages)-1].Content = resText
	chat.Messages[len(chat.Messages)-1].Pending = false

	if _, err := chats.Doc(chat.ID).Set(ctx, chat); err != nil {
		return nil, fmt.Errorf("chatplan: saving chat document: %w", err)
	}

	messages := make([]*frontendapi.ChatMessage, len(chat.Messages))
	for i, message := range chat.Messages {
		msg := &frontendapi.ChatMessage{
			Content:   message.Content,
			ImageUrls: message.ImageURLs,
			Pending:   message.Pending,
		}
		switch message.Role {
		case cookchatdb.ChatRoleUser:
			msg.Role = frontendapi.ChatMessage_ROLE_USER
		case cookchatdb.ChatRoleAssistant:
			msg.Role = frontendapi.ChatMessage_ROLE_ASSISTANT
		}
		messages[i] = msg
	}
	messages[len(messages)-1].Urls = generation.urls

	return &frontendapi.ChatPlanResponse{
		ChatId:   chat.ID,
		Messages: messages,
	}, nil
}

const maxAttachedImageBytes = 5 << 20

var firebaseStorageEndpoint = "https://firebasestorage.googleapis.com"

func downloadFirebaseImage(ctx context.Context, imageURL, filesBucket, userID string) ([]byte, string, error) {
	parsed, err := url.Parse(imageURL)
	if err != nil {
		return nil, "", fmt.Errorf("chatplan: parsing image URL: %w", err)
	}
	if parsed.Scheme != "gs" || parsed.Host != filesBucket {
		return nil, "", errors.New("chatplan: image URL references unexpected bucket")
	}

	objectPath := strings.TrimPrefix(parsed.Path, "/")
	if objectPath == "" || !strings.HasPrefix(objectPath, userID+"/") {
		return nil, "", errors.New("chatplan: image URL references unexpected user")
	}

	downloadURL := firebaseStorageEndpoint + "/v0/b/" +
		url.PathEscape(filesBucket) + "/o/" + url.PathEscape(objectPath) + "?alt=media"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("chatplan: creating Firebase Storage request: %w", err)
	}
	// Firebase Storage Security Rules evaluate the end user's ID token. Deliberately
	// do not use application default credentials or the server service account.
	httpReq.Header.Set("Authorization", "Firebase "+firebaseauth.RawTokenFromContext(ctx))

	res, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, "", fmt.Errorf("chatplan: fetching attached image: %w", err)
	}
	defer func() {
		_ = res.Body.Close()
	}()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return nil, "", fmt.Errorf("chatplan: unexpected Firebase Storage response status: %s", res.Status)
	}
	if res.ContentLength > maxAttachedImageBytes {
		return nil, "", errors.New("chatplan: attached image exceeds 5 MiB")
	}

	mimeType := strings.TrimSpace(strings.Split(res.Header.Get("Content-Type"), ";")[0])
	if !strings.HasPrefix(mimeType, "image/") {
		return nil, "", fmt.Errorf("chatplan: unsupported attached image content type: %q", mimeType)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxAttachedImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("chatplan: reading attached image: %w", err)
	}
	if len(data) > maxAttachedImageBytes {
		return nil, "", errors.New("chatplan: attached image exceeds 5 MiB")
	}
	return data, mimeType, nil
}

// kyounoRyouriRecipeID returns the numeric recipe ID from a Minna no Kyou no Ryouri
// recipe URL, which looks like https://www.kyounoryouri.jp/recipe/12345_title.html.
// It returns an empty string if the URL is not such a recipe URL.
func kyounoRyouriRecipeID(url string) string {
	rest, ok := strings.CutPrefix(url, "https://www.kyounoryouri.jp/recipe/")
	if !ok {
		return ""
	}
	end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
	if end == -1 {
		return rest
	}
	return rest[:end]
}

// sirogohanRecipeID returns the recipe slug from a Sirogohan.com recipe URL, which
// looks like https://www.sirogohan.com/recipe/butabaradaikon/. It returns an empty
// string if the URL is not such a recipe URL, including for the recipe index pages.
func sirogohanRecipeID(url string) string {
	rest, ok := strings.CutPrefix(url, "https://www.sirogohan.com/recipe/")
	if !ok {
		return ""
	}
	slug, _, _ := strings.Cut(rest, "/")
	if slug == "" || slug == "index" {
		return ""
	}
	if strings.ContainsFunc(slug, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
	}) {
		return ""
	}
	return slug
}

// mentionsHotcook returns whether the user has brought up the Hot Cook in the chat.
func mentionsHotcook(messages []cookchatdb.ChatMessage) bool {
	for _, message := range messages {
		if message.Role != cookchatdb.ChatRoleUser {
			continue
		}
		content := strings.ToLower(message.Content)
		if strings.Contains(content, "ホットクック") || strings.Contains(content, "hotcook") || strings.Contains(content, "hot cook") {
			return true
		}
	}
	return false
}

// hotcookRecipes returns the Hot Cook recipes to offer in the chat. The official list
// is only loaded once the user asks for Hot Cook recipes.
func (h *Handler) hotcookRecipes(ctx context.Context, messages []cookchatdb.ChatMessage) llm.HotcookRecipes {
	if !mentionsHotcook(messages) {
		return llm.HotcookRecipes{}
	}
	res := llm.HotcookRecipes{
		Requested: true,
		Model:     hotcook.DefaultModel,
		URLPrefix: hotcook.RecipeURL(hotcook.DefaultModel, ""),
	}
	recipes, err := h.hotcook.List(ctx, hotcook.DefaultModel)
	if err != nil {
		slog.WarnContext(ctx, "chatplan: could not load Hot Cook recipe list", "error", err)
		return res
	}
	var list strings.Builder
	for _, recipe := range recipes {
		list.WriteString(recipe.Code)
		list.WriteString(": ")
		list.WriteString(recipe.Title)
		list.WriteString("\n")
	}
	res.Recipes = list.String()
	return res
}

// tarosukeRecipeID returns the article slug from a tarosuke.jp article URL, which looks
// like https://tarosuke.jp/hotcook-balsamic-chicken/. The site only covers the Hot Cook.
// It returns an empty string if the URL is not an article URL, such as for category
// and information pages.
func tarosukeRecipeID(url string) string {
	rest, ok := strings.CutPrefix(url, "https://tarosuke.jp/")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "?")
	rest, _, _ = strings.Cut(rest, "#")
	slug := strings.TrimSuffix(rest, "/")
	switch slug {
	case "", "about", "contact", "privacy-policy", "feed", "sitemap":
		return ""
	}
	if strings.ContainsFunc(slug, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
	}) {
		return ""
	}
	return slug
}

// hotcookTitle marks a recipe title as a Hot Cook recipe so it stands out wherever
// recipes are listed.
func hotcookTitle(title string) string {
	return applianceTitle("ホットクック", title)
}

// applianceTitle marks a recipe title with the appliance it is for, unless the title
// already names it.
func applianceTitle(appliance, title string) string {
	if strings.Contains(title, appliance) {
		return title
	}
	return "【" + appliance + "】" + title
}

// recolteTitle marks a recipe title as a récolte automatic cooking pot recipe. The brand
// is included so the recipe is found when searching for either レコルト or 自動調理ポット.
func recolteTitle(title string) string {
	if strings.Contains(title, "レコルト") {
		return title
	}
	return "【レコルト" + recolte.ProductName + "】" + strings.TrimPrefix(title, "【"+recolte.ProductName+"】")
}

// mentionsRecolte returns whether the user has brought up the récolte automatic cooking
// pot in the chat.
func mentionsRecolte(messages []cookchatdb.ChatMessage) bool {
	for _, message := range messages {
		if message.Role != cookchatdb.ChatRoleUser {
			continue
		}
		content := strings.ToLower(message.Content)
		for _, keyword := range []string{"自動調理ポット", "レコルト", "recolte", "récolte", "automatic cooking pot"} {
			if strings.Contains(content, keyword) {
				return true
			}
		}
	}
	return false
}

// recolteRecipes returns the automatic cooking pot recipes to offer in the chat. The
// official list is only loaded once the user asks for them.
func (h *Handler) recolteRecipes(ctx context.Context, messages []cookchatdb.ChatMessage) llm.RecolteRecipes {
	if !mentionsRecolte(messages) {
		return llm.RecolteRecipes{}
	}
	res := llm.RecolteRecipes{
		Requested: true,
		URLPrefix: recolte.SiteURL + "/recipe/",
	}
	recipes, err := h.recolte.List(ctx)
	if err != nil {
		slog.WarnContext(ctx, "chatplan: could not load automatic cooking pot recipe list", "error", err)
		return res
	}
	var list strings.Builder
	for _, recipe := range recipes {
		list.WriteString(recipe.ID)
		list.WriteString(": ")
		list.WriteString(recipe.Title)
		list.WriteString("\n")
	}
	res.Recipes = list.String()
	return res
}

// recolteRecipeID returns the recipe ID from a récolte recipe URL, which looks like
// https://recolte-jp.com/recipe/23703/. It returns an empty string if the URL is not
// such a recipe URL.
func recolteRecipeID(url string) string {
	rest, ok := strings.CutPrefix(url, "https://recolte-jp.com/recipe/")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "?")
	id := strings.TrimSuffix(rest, "/")
	if id == "" || strings.ContainsFunc(id, func(r rune) bool { return r < '0' || r > '9' }) {
		return ""
	}
	return id
}

// retellRecipe has the model retell the description, steps, and notes of a recipe taken
// from a manufacturer's site, as the crawler does for other sites. Everything else,
// including ingredients and quantities, is kept from the original.
func (h *Handler) retellRecipe(ctx context.Context, original *cookchatdb.RecipeContent) (*cookchatdb.RecipeContent, error) {
	originalJSON, err := json.Marshal(original)
	if err != nil {
		return nil, fmt.Errorf("chatplan: marshalling recipe to retell: %w", err)
	}
	res, err := h.genAI.Models.GenerateContent(ctx, "gemini-4-hydrogen", genai.Text(string(originalJSON)), &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(llm.RetellApplianceRecipePrompt(), genai.RoleModel),
		ResponseMIMEType:  "application/json",
		ResponseSchema:    cookchatdb.RecipeContentSchema,
	})
	if err != nil {
		return nil, fmt.Errorf("chatplan: retelling recipe: %w", err)
	}
	var retold cookchatdb.RecipeContent
	if err := json.Unmarshal([]byte(res.Text()), &retold); err != nil {
		return nil, fmt.Errorf("chatplan: unmarshalling retold recipe: %w", err)
	}
	return mergeRetoldRecipe(original, &retold)
}

// mergeRetoldRecipe takes only the retold prose from retold, so that the model cannot
// change the title, ingredients, or number of steps.
func mergeRetoldRecipe(original, retold *cookchatdb.RecipeContent) (*cookchatdb.RecipeContent, error) {
	if len(retold.Steps) != len(original.Steps) {
		return nil, fmt.Errorf("chatplan: retold recipe has %d steps, want %d", len(retold.Steps), len(original.Steps))
	}
	merged := *original
	merged.Steps = make([]cookchatdb.RecipeStep, len(original.Steps))
	for i, step := range retold.Steps {
		description := strings.TrimSpace(step.Description)
		if description == "" {
			return nil, fmt.Errorf("chatplan: retold recipe has an empty step %d", i)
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

// hotcookRecipeID returns the recipe code from a COCORO KITCHEN Hot Cook recipe URL,
// which looks like https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/KN-HW16E/R4007.
// The same recipe is published under each model that supports it, so the model is
// not part of the ID. It returns an empty string if the URL is not such a recipe URL.
func hotcookRecipeID(url string) string {
	rest, ok := strings.CutPrefix(url, "https://cocoroplus.jp.sharp/kitchen/recipe/hotcook/")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "?")
	rest = strings.TrimSuffix(rest, "/")
	code := rest[strings.LastIndex(rest, "/")+1:]
	digits, ok := strings.CutPrefix(code, "R")
	if !ok || digits == "" {
		return ""
	}
	if strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return ""
	}
	return code
}

func (h *Handler) savePlan(ctx context.Context, recipeContents []cookchatdb.RecipeContent, start time.Time, index int) (cookchatdb.Plan, error) {
	language := i18n.UserLanguage(ctx)
	var grp errgroup.Group
	plan := cookchatdb.Plan{
		Recipes: make([]string, 0, len(recipeContents)),
	}
	for _, content := range recipeContents {
		grp.Go(func() error {
			recipeID := h.store.Collection("recipes").NewDoc().ID
			docID := "chatplan-" + recipeID
			recipe := cookchatdb.Recipe{
				ID:           recipeID,
				Source:       cookchatdb.RecipeSourceAI,
				Status:       cookchatdb.RecipeStatusProcessing,
				Content:      content,
				LanguageCode: language,
			}

			if url := content.SourceURL; url != "" {
				switch {
				case strings.HasPrefix(url, "https://delishkitchen.tv/recipes/"):
					recipe.Source = cookchatdb.RecipeSourceDelishKitchen
					recipe.SourceID = url[len("https://delishkitchen.tv/recipes/"):]
					docID = "delishkitchen-" + recipe.SourceID
				case strings.HasPrefix(url, "https://www.orangepage.net/news-daily/"):
					recipe.Source = cookchatdb.RecipeSourceOrangePage
					recipe.SourceID = url[len("https://www.orangepage.net/news-daily/"):]
					docID = "orangepage-" + recipe.SourceID
				case kyounoRyouriRecipeID(url) != "":
					recipe.Source = cookchatdb.RecipeSourceKyounoRyouri
					recipe.SourceID = kyounoRyouriRecipeID(url)
					docID = "kyounoryouri-" + recipe.SourceID
				case sirogohanRecipeID(url) != "":
					recipe.Source = cookchatdb.RecipeSourceSirogohan
					recipe.SourceID = sirogohanRecipeID(url)
					docID = "sirogohan-" + recipe.SourceID
				case recolteRecipeID(url) != "":
					recipe.Source = cookchatdb.RecipeSourceRecolte
					recipe.SourceID = recolteRecipeID(url)
					docID = "recolte-" + recipe.SourceID
				case hotcookRecipeID(url) != "":
					recipe.Source = cookchatdb.RecipeSourceHotcook
					recipe.SourceID = hotcookRecipeID(url)
					docID = "hotcook-" + recipe.SourceID
				case tarosukeRecipeID(url) != "":
					recipe.Source = cookchatdb.RecipeSourceTarosuke
					recipe.SourceID = tarosukeRecipeID(url)
					docID = "tarosuke-" + recipe.SourceID
					recipe.Content.Title = hotcookTitle(recipe.Content.Title)
				case strings.HasPrefix(url, "https://cookpad.com/recipe/"):
					recipe.Source = cookchatdb.RecipeSourceCookpad
					recipe.SourceID = url[len("https://cookpad.com/recipe/"):]
					docID = "cookpad-" + recipe.SourceID
				}
			}

			if existing, err := h.store.Collection("recipes").Doc(docID).Get(ctx); status.Code(err) != codes.NotFound {
				idAny, _ := existing.DataAt("id")
				if idStr, ok := idAny.(string); ok {
					plan.Recipes = append(plan.Recipes, idStr)
					return nil
				}
			}

			if recipe.Source == cookchatdb.RecipeSourceHotcook {
				// The model only picks the recipe. Its ingredients and steps must come from
				// the official recipe since appliance settings cannot be guessed.
				official, err := h.hotcook.Recipe(ctx, hotcook.DefaultModel, recipe.SourceID)
				if err != nil {
					slog.WarnContext(ctx, "chatplan: could not load official Hot Cook recipe, saving as AI recipe", "code", recipe.SourceID, "error", err)
					recipe.Source = cookchatdb.RecipeSourceAI
					recipe.SourceID = ""
					docID = "chatplan-" + recipeID
				} else {
					official.Title = hotcookTitle(official.Title)
					official.Description = content.Description
					recipe.Content = *official
					recipe.LanguageCode = string(cookchatdb.LanguageCodeJa)
				}
			}
			if recipe.Source == cookchatdb.RecipeSourceRecolte {
				// As with the Hot Cook, the model only picks the recipe. The site does not
				// allow copying its text, so the official recipe is retold before saving.
				official, err := h.recolte.Recipe(ctx, recipe.SourceID)
				if err == nil {
					official, err = h.retellRecipe(ctx, official)
				}
				if err != nil {
					slog.WarnContext(ctx, "chatplan: could not load official automatic cooking pot recipe, saving as AI recipe", "id", recipe.SourceID, "error", err)
					recipe.Source = cookchatdb.RecipeSourceAI
					recipe.SourceID = ""
					docID = "chatplan-" + recipeID
				} else {
					official.Title = recolteTitle(official.Title)
					recipe.Content = *official
					recipe.LanguageCode = string(cookchatdb.LanguageCodeJa)
				}
			}

			rDoc := h.store.Collection("recipes").Doc(docID)
			if _, err := rDoc.Create(ctx, recipe); err != nil {
				return fmt.Errorf("chatplan: saving recipe %q: %w", recipe.ID, err)
			}
			plan.Recipes = append(plan.Recipes, recipeID)

			return nil
		})
	}
	if err := grp.Wait(); err != nil {
		return cookchatdb.Plan{}, err
	}

	userID := firebaseauth.TokenFromContext(ctx).UID

	plansCol := h.store.Collection("users").Doc(userID).Collection("plans")
	planDoc := plansCol.NewDoc()
	plan.ID = planDoc.ID
	plan.ScheduledAt = start.Add(time.Duration(index) * 24 * time.Hour)
	plan.CreatedAt = start
	plan.Status = cookchatdb.PlanStatusProcessing
	if _, err := planDoc.Set(ctx, plan); err != nil {
		return plan, fmt.Errorf("chatplan: failed to set plan document: %w", err)
	}

	return plan, nil
}
