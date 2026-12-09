package datasync

import (
	"context"
	"errors"
	"log/slog"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"relay/engine"
)

type transferForm struct {
	Setup   *previewForm `json:"setup"`
	Confirm bool         `json:"confirm"`
}

func (f *transferForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Setup, rule.Required))
}

func Transfer(r *web.Request) *web.Response {
	input, err := r.Validate[transferForm]()
	if err != nil {
		return web.Fail(err)
	}
	if !input.Confirm {
		return web.Abortf(422, "Confirm replacing the selected destination tables first.")
	}
	request, err := input.Setup.resolve(r)
	if err != nil {
		return web.Fail(err)
	}
	token := newToken()
	return startJob(r, token, nil, func(ctx context.Context, progress func(engine.Progress)) (any, any, error) {
		run, err := beginRun(ctx, token, "transfer", *input.Setup, request.sourceName, request.targetName)
		if err != nil {
			return nil, nil, errors.New("Could not create the transfer history entry.")
		}
		request.Progress = progress
		counts, err := engine.Transfer(ctx, request.SyncRequest)
		status := "succeeded"
		if err != nil {
			status = "failed"
		}
		response := map[string]any{"counts": counts}
		if errorSaving := run.finish(ctx, status, counts); errorSaving != nil {
			slog.Error("Could not save transfer history", "run_id", run.ID)
			response["history_warning"] = true
		}
		return nil, response, err
	})
}
