package datasync

import (
	"context"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"relay/engine"
)

type SyncRun struct {
	ID             int64                  `json:"id"`
	JobToken       string                 `json:"-"`
	Kind           string                 `json:"kind"`
	SourceName     string                 `json:"source_name"`
	SourceDatabase string                 `json:"source_database"`
	TargetName     string                 `json:"target_name"`
	TargetDatabase string                 `json:"target_database"`
	Status         string                 `json:"status"`
	StartedAt      time.Time              `json:"started_at"`
	FinishedAt     *time.Time             `json:"finished_at"`
	Counts         db.JSON[engine.Counts] `json:"counts"`
}

func beginRun(ctx context.Context, token, kind string, setup previewForm, sourceName, targetName string) (SyncRun, error) {
	run := SyncRun{
		JobToken: token, Kind: kind, Status: "running", StartedAt: time.Now().UTC(),
		SourceName: sourceName, SourceDatabase: setup.Source.Database,
		TargetName: targetName, TargetDatabase: setup.Target.Database,
		Counts: db.NewJSON(engine.Counts{}),
	}
	err := model.Create(ctx, &run)
	return run, err
}

func History(r *web.Request) *web.Response {
	offset, err := queryIndex(r, "offset")
	if err != nil {
		return web.Abortf(422, "The sync history page is invalid.")
	}
	const pageSize = 25
	runs, err := model.Query[SyncRun]().OrderByDesc("id").Offset(offset).Limit(pageSize + 1).Get(r)
	if err != nil {
		return web.Fail(err)
	}
	more := len(runs) > pageSize
	if more {
		runs = runs[:pageSize]
	}
	jobs.Lock()
	for index := range runs {
		run := &runs[index]
		if run.Status == "running" {
			if item := jobs.items[run.JobToken]; item == nil || !item.running {
				run.Status = "interrupted"
			}
		}
	}
	jobs.Unlock()
	return web.JSON(map[string]any{"runs": runs, "more": more})
}

func (run *SyncRun) finish(ctx context.Context, status string, counts engine.Counts) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	run.FinishedAt = &now
	run.Status = status
	run.Counts = db.NewJSON(counts)
	return model.Save(ctx, run)
}
