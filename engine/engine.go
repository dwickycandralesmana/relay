package engine

import "context"

type Connection struct {
	Driver   string `json:"driver"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	TLS      bool   `json:"tls"`
	Path     string `json:"path"`
}

type Endpoint struct {
	Connection Connection `json:"connection"`
	Database   string     `json:"database"`
}

type Mapping struct {
	Source  string     `json:"source"`
	Target  string     `json:"target"`
	Columns []string   `json:"columns,omitempty"`
	Filter  *RowFilter `json:"filter,omitempty"`
}

type SyncRequest struct {
	Source      Endpoint
	Target      Endpoint
	Tables      []Mapping
	Fingerprint string
	Operations  [][]string
	Excluded    []int
	skipped     map[int]bool
	action      string
	Progress    func(Progress)
}

type Progress struct {
	Stage  string `json:"stage"`
	Table  int    `json:"table"`
	Tables int    `json:"tables"`
	Name   string `json:"name"`
	Rows   int64  `json:"rows"`
}

func (input SyncRequest) report(progress Progress) {
	if input.Progress != nil {
		input.Progress(progress)
	}
}

func Compare(ctx context.Context, input SyncRequest) (Preview, error) {
	input.action = "preview"
	result, _, err := synchronize(ctx, input)
	return result, err
}

func Apply(ctx context.Context, input SyncRequest) (Counts, error) {
	input.action = "apply"
	_, result, err := synchronize(ctx, input)
	return result, err
}

func (p Preview) Apply(ctx context.Context, input SyncRequest) (Counts, error) {
	input.Fingerprint = p.Fingerprint
	input.skipped = make(map[int]bool)
	for index, table := range p.Tables {
		if table.Error != "" {
			input.skipped[index] = true
		}
	}
	return Apply(ctx, input)
}
