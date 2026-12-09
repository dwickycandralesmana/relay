package datasync

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"relay/engine"
	"relay/models"
)

type endpoint struct {
	ID       int64  `json:"id"`
	Database string `json:"database"`
}

func (e *endpoint) Rules() validation.Rules {
	return validation.For(e,
		rule.Field(&e.ID, rule.Required, rule.Min(1)),
		rule.Field(&e.Database, rule.Required, rule.Max(255)),
	)
}

type mapping engine.Mapping

func (m *mapping) Rules() validation.Rules {
	return validation.For(m,
		rule.Field(&m.Source, rule.Required, rule.Max(255)),
		rule.Field(&m.Target, rule.Required, rule.Max(255)),
		rule.Field(&m.Columns, rule.Each(rule.Max(255))),
	)
}

type previewForm struct {
	Source *endpoint `json:"source"`
	Target *endpoint `json:"target"`
	Tables []mapping `json:"tables"`
}

func (f *previewForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Source, rule.Required),
		rule.Field(&f.Target, rule.Required),
		rule.Field(&f.Tables, rule.Required),
	)
}

type reviewForm struct {
	Token      string     `json:"token"`
	Operations [][]string `json:"operations"`
	Excluded   []int      `json:"excluded"`
}

func (f *reviewForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Token, rule.Required, rule.Size(43), rule.Regex(`^[A-Za-z0-9_-]+$`)),
		rule.Field(&f.Operations, rule.Required),
		rule.Field(&f.Excluded, rule.Each(rule.Min(1))),
	)
}

type applyForm struct {
	Token         string `json:"script_token"`
	Excluded      []int  `json:"excluded"`
	ConfirmDelete bool   `json:"confirm_delete"`
}

func (f *applyForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Token, rule.Required, rule.Size(43), rule.Regex(`^[A-Za-z0-9_-]+$`)),
		rule.Field(&f.Excluded, rule.Each(rule.Min(1))),
	)
}

type previewResult struct {
	engine.Preview
	Setup      previewForm
	Target     engine.Endpoint
	SourceName string
	TargetName string
}

type reviewResult struct {
	engine.Script
	Preview   *previewResult
	Selection reviewForm
}

func Preview(r *web.Request) *web.Response {
	input, err := r.Validate[previewForm]()
	if err != nil {
		return web.Fail(err)
	}
	request, err := input.resolve(r)
	if err != nil {
		return web.Fail(err)
	}
	token := newToken()
	return startJob(r, token, nil, func(ctx context.Context, progress func(engine.Progress)) (any, any, error) {
		request.Progress = progress
		preview, err := engine.Compare(ctx, request.SyncRequest)
		if err != nil {
			return nil, nil, err
		}
		return &previewResult{
			Preview: preview, Setup: input, Target: request.Target,
			SourceName: request.sourceName, TargetName: request.targetName,
		}, map[string]any{
			"token": token, "tables": preview.Tables, "time_zones": preview.TimeZones,
			"compared_at": date.Now(ctx).Format(time.RFC3339),
		}, nil
	})
}

func MappingColumns(r *web.Request) *web.Response {
	input, err := r.Validate[previewForm]()
	if err != nil {
		return web.Fail(err)
	}
	if len(input.Tables) != 1 {
		return web.Abortf(422, "Select one table mapping to view its columns.")
	}
	request, err := input.resolve(r)
	if err != nil {
		return web.Fail(err)
	}
	ctx, cancel := context.WithTimeout(r, 15*time.Second)
	defer cancel()
	columns, err := engine.MappingColumns(ctx, request.SyncRequest, request.Tables[0])
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(columns)
}

func PreviewWindow(r *web.Request) *web.Response {
	_, _, result := lookupJob(r, r.PathValue("job"))
	preview, ok := result.(*previewResult)
	if !ok {
		return web.Abortf(409, "The preview is still loading or has expired.")
	}
	query, err := r.Bind[engine.RowWindowQuery]()
	if err != nil {
		return web.Fail(err)
	}
	window, err := preview.Window(r, query)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(window)
}

func PreviewRows(r *web.Request) *web.Response {
	_, _, result := lookupJob(r, r.PathValue("job"))
	preview, ok := result.(*previewResult)
	if !ok {
		return web.Abortf(409, "The preview is still loading or has expired.")
	}
	table, err := queryIndex(r, "table")
	if err != nil {
		return web.Abortf(422, "The preview table is invalid.")
	}
	offset, err := queryIndex(r, "offset")
	if err != nil {
		return web.Abortf(422, "The preview page is invalid.")
	}
	if r.Method == http.MethodPost {
		selection, err := r.Bind[struct {
			Operations []string `json:"operations"`
			Excluded   []int    `json:"excluded"`
		}]()
		if err != nil {
			return web.Fail(err)
		}
		rows, err := preview.SelectedPage(r, table, offset, selection.Operations, selection.Excluded)
		if err != nil {
			return web.Abortf(422, "%v", err)
		}
		return web.JSON(rows)
	}
	rows, err := preview.Page(r, table, r.URL.Query().Get("filter"), offset)
	if err != nil {
		return web.Abortf(422, "%v", err)
	}
	return web.JSON(rows)
}

func Review(r *web.Request) *web.Response {
	input, err := r.Validate[reviewForm]()
	if err != nil {
		return web.Fail(err)
	}
	if !validOperations(input.Operations) {
		return web.Abortf(422, "The sync operation selection is invalid.")
	}
	parent, _, result := lookupJob(r, input.Token)
	preview, ok := result.(*previewResult)
	if !ok {
		return web.Abortf(409, "The preview has expired. Run Compare & preview again.")
	}
	token := newToken()
	return startJob(r, token, parent, func(ctx context.Context, progress func(engine.Progress)) (any, any, error) {
		request := engine.SyncRequest{
			Target: preview.Target, Operations: input.Operations, Excluded: input.Excluded, Progress: progress,
		}
		script, err := preview.Review(ctx, token, request)
		if err != nil {
			return nil, nil, err
		}
		return &reviewResult{Script: script, Preview: preview, Selection: input}, map[string]any{
			"token": token, "script": script,
		}, nil
	})
}

func ScriptPage(r *web.Request) *web.Response {
	_, _, result := lookupJob(r, r.PathValue("job"))
	review, ok := result.(*reviewResult)
	if !ok {
		return web.Abortf(409, "The SQL preview is still loading or has expired.")
	}
	offset, err := queryIndex(r, "offset")
	if err != nil {
		return web.Abortf(422, "The SQL preview page is invalid.")
	}
	rows, err := review.Page(r, offset)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(rows)
}

func ExportScript(r *web.Request) *web.Response {
	_, _, result := lookupJob(r, r.PathValue("job"))
	review, ok := result.(*reviewResult)
	if !ok {
		return web.Abortf(409, "The SQL preview has expired.")
	}
	input, err := r.Bind[struct {
		Excluded []int `json:"excluded"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	return web.Stream(func(w io.Writer) error {
		return review.Write(r.Context(), w, input.Excluded)
	}).WithHeader("Content-Type", "text/plain; charset=utf-8")
}

func Apply(r *web.Request) *web.Response {
	input, err := r.Validate[applyForm]()
	if err != nil {
		return web.Fail(err)
	}
	parent, _, result := lookupJob(r, input.Token)
	review, ok := result.(*reviewResult)
	if !ok {
		return web.Abortf(409, "Open Preview SQL before running the sync.")
	}

	jobs.Lock()
	previewJob := parent.parent
	if previewJob.applying {
		jobs.Unlock()
		return web.Abortf(409, "This preview is being applied or has already been applied. Run Compare & preview again to start another sync.")
	}
	previewJob.applying = true
	jobs.Unlock()

	token := newToken()
	return startJob(r, token, parent, func(ctx context.Context, progress func(engine.Progress)) (any, any, error) {
		completed := false
		defer func() {
			jobs.Lock()
			previewJob.applying = completed
			jobs.Unlock()
		}()
		run, err := beginRun(ctx, token, "sync", review.Preview.Setup, review.Preview.SourceName, review.Preview.TargetName)
		if err != nil {
			return nil, nil, errors.New("Could not create the sync history entry.")
		}
		status := "failed"
		var counts engine.Counts
		response := make(map[string]any)
		defer func() {
			if err := run.finish(ctx, status, counts); err != nil {
				slog.Error("Could not save sync history", "run_id", run.ID)
				response["history_warning"] = true
			}
		}()
		if !input.ConfirmDelete {
			hasDeletes, err := review.HasDeletes(ctx, input.Excluded)
			if err != nil {
				return nil, nil, err
			}
			if hasDeletes {
				status = "confirmation_required"
				return nil, nil, jobFailure{422, errors.New("Confirm the selected deletes from the destination first.")}
			}
		}
		request, err := review.Preview.Setup.resolve(ctx)
		if err != nil {
			status = "connection_unavailable"
			return nil, nil, err
		}
		request.Progress = progress
		request.Operations = review.Selection.Operations
		request.Excluded = append(slices.Clone(review.Selection.Excluded), input.Excluded...)
		status = "interrupted"
		counts, err = review.Preview.Apply(ctx, request.SyncRequest)
		completed = err == nil || errors.Is(err, engine.ErrStale)
		if err != nil {
			status = "failed"
			if errors.Is(err, engine.ErrStale) {
				status = "preview_changed"
			}
			return nil, nil, err
		}
		status = "succeeded"
		response["counts"] = counts
		return nil, response, nil
	})
}

func queryIndex(r *web.Request, name string) (int, error) {
	value, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || value < 0 {
		return 0, errors.New("The index is invalid.")
	}
	return value, nil
}

func newToken() string {
	var bytes [32]byte
	rand.Read(bytes[:])
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}

type resolvedSetup struct {
	engine.SyncRequest
	sourceName string
	targetName string
}

func (form previewForm) resolve(ctx context.Context) (resolvedSetup, error) {
	source, target, err := form.loadProfiles(ctx)
	if err != nil {
		return resolvedSetup{}, err
	}
	left, err := source.Resolve(ctx)
	if err != nil {
		return resolvedSetup{}, web.Errorf(422, "Source connection %q: %w", source.Name, err)
	}
	right := left
	if source.ID != target.ID {
		right, err = target.Resolve(ctx)
		if err != nil {
			return resolvedSetup{}, web.Errorf(422, "Destination connection %q: %w", target.Name, err)
		}
	}

	tables := make([]engine.Mapping, 0, len(form.Tables))
	for _, table := range form.Tables {
		tables = append(tables, engine.Mapping(table))
	}
	return resolvedSetup{
		SyncRequest: engine.SyncRequest{
			Source: engine.Endpoint{Connection: left, Database: form.Source.Database},
			Target: engine.Endpoint{Connection: right, Database: form.Target.Database},
			Tables: tables,
		},
		sourceName: source.Name,
		targetName: target.Name,
	}, nil
}

func (form previewForm) loadProfiles(ctx context.Context) (models.Connection, models.Connection, error) {
	source, err := model.Find[models.Connection](ctx, form.Source.ID)
	if err != nil {
		return models.Connection{}, models.Connection{}, err
	}
	if form.Source.ID == form.Target.ID {
		return source, source, nil
	}
	target, err := model.Find[models.Connection](ctx, form.Target.ID)
	return source, target, err
}
