package models

import (
	"go.laravel.com/crypt"

	"relay/engine"
)

type Connection struct {
	ID       int64                               `json:"id"`
	Name     string                              `json:"name"`
	IsDemo   bool                                `json:"is_demo"`
	Settings crypt.Encrypted[ConnectionSettings] `json:"-"`
}

type ConnectionSettings struct {
	engine.Connection `json:",inline"`
	KeychainItem      string `json:"keychain_item,omitempty"`
}

type ConnectionDetails struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsDemo   bool   `json:"is_demo"`
	Driver   string `json:"driver"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
	TLS      bool   `json:"tls"`
	Path     string `json:"path,omitempty"`
}

func (connection Connection) Details() ConnectionDetails {
	settings := connection.Settings.Value
	return ConnectionDetails{
		ID: connection.ID, Name: connection.Name, IsDemo: connection.IsDemo,
		Driver: settings.Driver, Host: settings.Host, Port: settings.Port,
		Username: settings.Username, TLS: settings.TLS, Path: settings.Path,
	}
}
