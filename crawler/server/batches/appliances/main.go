// Copyright (c) CurioSwitch (choko@curioswitch.org)
// SPDX-License-Identifier: BUSL-1.1

// Command appliances imports the official recipes for the Sharp Hot Cook and the
// récolte automatic cooking pot so they can be found in recipe search.
//
// Recipes that are already stored are skipped, so the command can be rerun to resume
// an interrupted import or to pick up newly published recipes. Use -dry-run to see how
// many recipes and images an import would create without writing anything.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/storage"
	firebase "firebase.google.com/go/v4"
	"github.com/curioswitch/go-curiostack/server"
	"golang.org/x/sync/errgroup"
	"google.golang.org/genai"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/curioswitch/cookchat/common/cookchatdb"
	"github.com/curioswitch/cookchat/common/file"
	"github.com/curioswitch/cookchat/common/hotcook"
	"github.com/curioswitch/cookchat/common/image"
	"github.com/curioswitch/cookchat/common/recipegen"
	"github.com/curioswitch/cookchat/common/recolte"
	"github.com/curioswitch/cookchat/crawler/server/internal/config"
)

const (
	sourceAll = "all"

	// fetchInterval spaces out requests to the manufacturers' sites.
	fetchInterval = 500 * time.Millisecond
)

var confFiles embed.FS

var (
	sourceFlag  = flag.String("source", sourceAll, "recipes to import: hotcook, recolte, or all")
	limitFlag   = flag.Int("limit", 0, "maximum number of new recipes to import per source, 0 for no limit")
	dryRunFlag  = flag.Bool("dry-run", false, "fetch and count recipes without storing anything or generating images")
	workersFlag = flag.Int("workers", 4, "number of recipes to process at the same time")
)

// candidate is a recipe listed by a manufacturer's site.
type candidate struct {
	source cookchatdb.RecipeSource
	id     string
	title  string
}

func (c candidate) docID() string {
	return string(c.source) + "-" + c.id
}

// sites reads recipes from the manufacturers' sites.
type sites struct {
	hotcook *hotcook.Client
	recolte *recolte.Client
}

func newSites() *sites {
	httpClient := &http.Client{Timeout: 30 * time.Second}
	return &sites{
		hotcook: hotcook.NewClient(httpClient),
		recolte: recolte.NewClient(httpClient),
	}
}

// list returns the recipes of the selected sources.
func (s *sites) list(ctx context.Context, source string) ([]candidate, error) {
	var candidates []candidate
	if source == sourceAll || source == string(cookchatdb.RecipeSourceHotcook) {
		recipes, err := s.hotcook.List(ctx, hotcook.DefaultModel)
		if err != nil {
			return nil, fmt.Errorf("list Hot Cook recipes: %w", err)
		}
		for _, r := range recipes {
			candidates = append(candidates, candidate{source: cookchatdb.RecipeSourceHotcook, id: r.Code, title: r.Title})
		}
	}
	if source == sourceAll || source == string(cookchatdb.RecipeSourceRecolte) {
		recipes, err := s.recolte.List(ctx)
		if err != nil {
			return nil, fmt.Errorf("list récolte recipes: %w", err)
		}
		for _, r := range recipes {
			candidates = append(candidates, candidate{source: cookchatdb.RecipeSourceRecolte, id: r.ID, title: r.Title})
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("unknown source %q", source)
	}
	return candidates, nil
}

// content returns the recipe as published by the site.
func (s *sites) content(ctx context.Context, c candidate) (*cookchatdb.RecipeContent, error) {
	switch c.source { //nolint:exhaustive // Only appliance sources are listed.
	case cookchatdb.RecipeSourceHotcook:
		content, err := s.hotcook.Recipe(ctx, hotcook.DefaultModel, c.id)
		if err != nil {
			return nil, fmt.Errorf("fetch recipe: %w", err)
		}
		return content, nil
	case cookchatdb.RecipeSourceRecolte:
		content, err := s.recolte.Recipe(ctx, c.id)
		if err != nil {
			return nil, fmt.Errorf("fetch recipe: %w", err)
		}
		return content, nil
	default:
		return nil, fmt.Errorf("unsupported source %q", c.source)
	}
}

func main() {
	flag.Parse()
	os.Exit(server.Main(&config.Config{}, confFiles, runBatch))
}

func runBatch(ctx context.Context, conf *config.Config, _ *server.Server) error {
	var err error
	if *dryRunFlag {
		err = dryRun(ctx, newSites(), *sourceFlag, *limitFlag)
	} else {
		err = run(ctx, conf.Google.Project, conf.Google.Project+"-public", *sourceFlag, *limitFlag, *workersFlag)
	}
	if err != nil {
		return err
	}

	// server.Main expects callbacks to start a server. This command is a one-shot
	// batch, so exit after the callback has finished all work and cleanup.
	os.Exit(0)
	return nil
}

// limitPerSource keeps at most limit candidates of each source. A limit of zero keeps all.
func limitPerSource(candidates []candidate, limit int) []candidate {
	if limit <= 0 {
		return candidates
	}
	counts := map[cookchatdb.RecipeSource]int{}
	var limited []candidate
	for _, c := range candidates {
		if counts[c.source] >= limit {
			continue
		}
		counts[c.source]++
		limited = append(limited, c)
	}
	return limited
}

// dryRun fetches every recipe and reports what an import would create.
func dryRun(ctx context.Context, s *sites, source string, limit int) error {
	candidates, err := s.list(ctx, source)
	if err != nil {
		return err
	}
	candidates = limitPerSource(candidates, limit)

	recipes := map[cookchatdb.RecipeSource]int{}
	images := map[cookchatdb.RecipeSource]int{}
	failed := 0
	for _, c := range candidates {
		content, err := s.content(ctx, c)
		if err != nil {
			failed++
			slog.WarnContext(ctx, "could not read recipe", "source", c.source, "sourceId", c.id, "title", c.title, "error", err)
		} else {
			recipes[c.source]++
			// One main image and one image per step.
			images[c.source] += 1 + len(content.Steps)
		}
		if err := sleep(ctx, fetchInterval); err != nil {
			return err
		}
	}
	for src, count := range recipes {
		slog.InfoContext(ctx, "dry run", "source", src, "recipes", count, "images", images[src])
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d recipes could not be read", failed, len(candidates))
	}
	return nil
}

func run(ctx context.Context, project, bucket, source string, limit, workers int) error {
	s := newSites()
	candidates, err := s.list(ctx, source)
	if err != nil {
		return err
	}

	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: project})
	if err != nil {
		return fmt.Errorf("create Firebase app: %w", err)
	}
	store, err := app.Firestore(ctx)
	if err != nil {
		return fmt.Errorf("create Firestore client: %w", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			slog.ErrorContext(ctx, "close Firestore client", "error", err)
		}
	}()

	storageClient, err := storage.NewGRPCClient(ctx)
	if err != nil {
		return fmt.Errorf("create Storage client: %w", err)
	}
	defer func() {
		if err := storageClient.Close(); err != nil {
			slog.ErrorContext(ctx, "close Storage client", "error", err)
		}
	}()

	genAI, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  project,
		Location: "global",
	})
	if err != nil {
		return fmt.Errorf("create GenAI client: %w", err)
	}
	processor := recipegen.NewPostProcessor(genAI, store, image.NewWriter(file.NewIO(storageClient, bucket)), recipegen.WithImageConcurrency(8))
	recipes := store.Collection("recipes")

	candidates, err = missing(ctx, recipes, candidates)
	if err != nil {
		return err
	}
	candidates = limitPerSource(candidates, limit)
	slog.InfoContext(ctx, "importing recipes", "project", project, "count", len(candidates))

	var grp errgroup.Group
	grp.SetLimit(workers)
	var completed, failed atomic.Int64
	for _, c := range candidates {
		if err := sleep(ctx, fetchInterval); err != nil {
			return err
		}
		grp.Go(func() error {
			// A recipe that cannot be read or processed should not stop the others.
			if err := importRecipe(ctx, s, genAI, processor, recipes, c); err != nil {
				failed.Add(1)
				slog.ErrorContext(ctx, "could not import recipe", "source", c.source, "sourceId", c.id, "title", c.title, "error", err)
				return nil
			}
			slog.InfoContext(ctx, "recipe imported", "progress", fmt.Sprintf("%d/%d", completed.Add(1), len(candidates)), "source", c.source, "sourceId", c.id, "title", c.title)
			return nil
		})
	}
	_ = grp.Wait()

	if n := failed.Load(); n > 0 {
		return fmt.Errorf("%d of %d recipes could not be imported; rerun to retry them", n, len(candidates))
	}
	return nil
}

// missing returns the candidates that are not stored yet.
func missing(ctx context.Context, recipes *firestore.CollectionRef, candidates []candidate) ([]candidate, error) {
	var result []candidate
	for _, c := range candidates {
		_, err := recipes.Doc(c.docID()).Get(ctx)
		switch {
		case err == nil:
			continue
		case status.Code(err) != codes.NotFound:
			return nil, fmt.Errorf("read recipe %s: %w", c.docID(), err)
		}
		result = append(result, c)
	}
	return result, nil
}

func importRecipe(ctx context.Context, s *sites, genAI *genai.Client, processor *recipegen.PostProcessor, recipes *firestore.CollectionRef, c candidate) error {
	content, err := s.content(ctx, c)
	if err != nil {
		return err
	}
	switch c.source { //nolint:exhaustive // Only appliance sources are listed.
	case cookchatdb.RecipeSourceHotcook:
		content.Title = hotcook.Title(content.Title)
	case cookchatdb.RecipeSourceRecolte:
		// The site does not allow copying its text, so retell it as chat plan does.
		content, err = recipegen.RetellApplianceRecipe(ctx, genAI, content)
		if err != nil {
			return fmt.Errorf("retell recipe: %w", err)
		}
		content.Title = recolte.Title(content.Title)
	}

	recipe := &cookchatdb.Recipe{
		ID:           recipes.NewDoc().ID,
		Source:       c.source,
		SourceID:     c.id,
		Status:       cookchatdb.RecipeStatusProcessing,
		Type:         cookchatdb.RecipeTypeUnknown,
		Genre:        cookchatdb.RecipeGenreUnknown,
		LanguageCode: string(cookchatdb.LanguageCodeJa),
		Content:      *content,
	}
	if err := postProcessWithRetry(ctx, processor, recipe); err != nil {
		return err
	}
	recipe.Status = cookchatdb.RecipeStatusActive
	// Create rather than set so a recipe saved by chat plan in the meantime is kept.
	if _, err := recipes.Doc(c.docID()).Create(ctx, recipe); err != nil && status.Code(err) != codes.AlreadyExists {
		return fmt.Errorf("write recipe: %w", err)
	}
	return nil
}

func postProcessWithRetry(ctx context.Context, processor *recipegen.PostProcessor, recipe *cookchatdb.Recipe) error {
	const maxAttempts = 6
	backoff := 10 * time.Second
	for attempt := 1; ; attempt++ {
		err := processor.PostProcessRecipe(ctx, recipe)
		if err == nil {
			return nil
		}
		if !isRetryable(err) || attempt == maxAttempts {
			return fmt.Errorf("post-process attempt %d: %w", attempt, err)
		}

		slog.WarnContext(ctx, "transient post-processing failure; retrying", "sourceId", recipe.SourceID, "attempt", attempt, "delay", backoff, "error", err)
		if err := sleep(ctx, backoff); err != nil {
			return err
		}

		// A failed post-processing attempt can leave partially generated fields.
		// Clear them so the retry regenerates every translation and image.
		recipe.LocalizedContent = nil
		recipe.ImageURL = ""
		recipe.StepImageURLs = nil
		backoff = min(backoff*2, time.Minute)
	}
}

func isRetryable(err error) bool {
	var apiErr genai.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("interrupted: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
