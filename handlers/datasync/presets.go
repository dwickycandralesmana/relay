package datasync

import (
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
)

type presetConfig struct {
	Setup      *previewForm `json:"setup"`
	Operations [][]string   `json:"operations"`
}

func (f *presetConfig) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Setup, rule.Required), rule.Field(&f.Operations, rule.Required))
}

type presetForm struct {
	Name          string        `json:"name"`
	Configuration *presetConfig `json:"configuration"`
}

func (f *presetForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Name, rule.Required, rule.Max(80)), rule.Field(&f.Configuration, rule.Required))
}

type SyncPreset struct {
	ID            int64                 `json:"id"`
	Name          string                `json:"name"`
	Configuration db.JSON[presetConfig] `json:"configuration"`
}

func Presets(r *web.Request) *web.Response {
	presets, err := model.Query[SyncPreset]().OrderBy("name").Get(r)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(presets)
}

func SavePreset(r *web.Request) *web.Response {
	input, err := r.Validate[presetForm]()
	if err != nil {
		return web.Fail(err)
	}
	name := strings.TrimSpace(input.Name)
	config := input.Configuration
	if name == "" || len(config.Operations) != len(config.Setup.Tables) || !validOperations(config.Operations) {
		return web.Abortf(422, "Enter a preset name and provide valid mappings and operations.")
	}
	if _, _, err := config.Setup.loadProfiles(r); err != nil {
		return web.Fail(err)
	}
	preset := SyncPreset{Name: name, Configuration: db.NewJSON(*config)}
	if err := model.Create(r, &preset); err != nil {
		if db.IsUniqueViolation(err) {
			return web.Abortf(422, "This preset name is already in use.")
		}
		return web.Fail(err)
	}
	return web.JSON(preset).WithStatus(201)
}

func RemovePreset(r *web.Request) *web.Response {
	preset, err := model.FromRoute[SyncPreset](r, "preset")
	if err != nil {
		return web.Fail(err)
	}
	if err := model.Delete(r, &preset); err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]bool{"deleted": true})
}

func validOperations(operations [][]string) bool {
	valid := []string{"insert", "update", "delete"}
	for _, table := range operations {
		if len(table) > len(valid) || slices.ContainsFunc(table, func(op string) bool {
			return !slices.Contains(valid, op)
		}) {
			return false
		}
	}
	return true
}
