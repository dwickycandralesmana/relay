package datasync

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"go.laravel.com/web"
	"relay/engine"
)

type jobStatus struct {
	State    string          `json:"state"`
	Progress engine.Progress `json:"progress"`
	Result   any             `json:"result,omitempty"`
	Message  string          `json:"message,omitempty"`
	Code     int             `json:"code,omitempty"`
}

type job struct {
	token     string
	owner     string
	parent    *job
	used      time.Time
	cancel    context.CancelFunc
	cancelled bool
	status    jobStatus
	result    any
	running   bool
	applying  bool
}

const jobIdle = 30 * time.Minute

var jobs = struct {
	sync.Mutex
	items map[string]*job
}{items: make(map[string]*job)}

type jobFailure struct {
	code int
	err  error
}

func (e jobFailure) Error() string { return e.err.Error() }

func startJob(r *web.Request, token string, parent *job, work func(context.Context, func(engine.Progress)) (any, any, error)) *web.Response {
	item := &job{
		token: token, owner: r.Session().ID(), parent: parent, used: time.Now(),
		running: true, status: jobStatus{State: "running"},
	}
	jobs.Lock()
	jobs.items[token] = item
	jobs.Unlock()

	r.Background(func(background context.Context) error {
		ctx, cancel := context.WithCancel(background)
		defer cancel()
		defer func() {
			jobs.Lock()
			defer jobs.Unlock()
			if item.running {
				item.running = false
				item.used = time.Now()
				item.status = jobStatus{State: "failed", Message: "The sync job stopped unexpectedly.", Code: 500}
			}
		}()
		jobs.Lock()
		item.cancel = cancel
		if item.cancelled {
			cancel()
		}
		jobs.Unlock()
		result, response, err := work(ctx, func(progress engine.Progress) {
			jobs.Lock()
			item.status.Progress = progress
			jobs.Unlock()
		})
		jobs.Lock()
		defer jobs.Unlock()
		item.running = false
		item.used = time.Now()
		if err == nil {
			item.result = result
			item.status.Result = response
			item.status.State = "ready"
			return nil
		}
		code := http.StatusUnprocessableEntity
		var failure jobFailure
		if errors.Is(err, engine.ErrStale) {
			code = http.StatusConflict
		} else if errors.As(err, &failure) {
			code = failure.code
		}
		item.status.State = "failed"
		item.status.Message = err.Error()
		item.status.Code = code
		return nil
	})

	return web.JSON(map[string]string{"token": token}).WithStatus(http.StatusAccepted)
}

func lookupJob(r *web.Request, token string) (*job, jobStatus, any) {
	jobs.Lock()
	defer jobs.Unlock()
	item := jobs.items[token]
	if item == nil || item.owner != r.Session().ID() {
		return nil, jobStatus{}, nil
	}
	now := time.Now()
	for ancestor := item; ancestor != nil; ancestor = ancestor.parent {
		ancestor.used = now
	}
	return item, item.status, item.result
}

func JobStatus(r *web.Request) *web.Response {
	item, status, _ := lookupJob(r, r.PathValue("job"))
	if item == nil {
		return web.Abortf(409, "The preview has expired. Run Compare & preview again.")
	}
	return web.JSON(status)
}

func CancelJob(r *web.Request) *web.Response {
	item, _, _ := lookupJob(r, r.PathValue("job"))
	if item == nil || item.parent != nil {
		return web.JSON(map[string]bool{"cancelled": false})
	}

	jobs.Lock()
	if item.running {
		item.cancelled = true
		if item.cancel != nil {
			item.cancel()
		}
		jobs.Unlock()
		return web.JSON(map[string]bool{"cancelled": true})
	}

	tokens := []string{item.token}
	for token, candidate := range jobs.items {
		for ancestor := candidate.parent; ancestor != nil; ancestor = ancestor.parent {
			if ancestor != item {
				continue
			}
			if candidate.running {
				jobs.Unlock()
				return web.JSON(map[string]bool{"cancelled": false})
			}
			tokens = append(tokens, token)
			break
		}
	}
	for _, token := range tokens {
		delete(jobs.items, token)
	}
	jobs.Unlock()
	if result, ok := item.result.(*previewResult); ok {
		result.Preview.Close()
	}
	return web.JSON(map[string]bool{"cancelled": false})
}

func PruneJobs(_ context.Context) error {
	now := time.Now()
	jobs.Lock()
	held := map[*job]bool{}
	for _, item := range jobs.items {
		if item.running || now.Sub(item.used) < jobIdle {
			for parent := item.parent; parent != nil; parent = parent.parent {
				held[parent] = true
			}
		}
	}
	var expired []any
	for token, item := range jobs.items {
		if !item.running && !held[item] && now.Sub(item.used) >= jobIdle {
			delete(jobs.items, token)
			expired = append(expired, item.result)
		}
	}
	jobs.Unlock()

	for _, value := range expired {
		switch result := value.(type) {
		case *previewResult:
			result.Preview.Close()
		case *reviewResult:
			result.Script.Close()
		}
	}
	return nil
}
