//go:build windows && !yozoradev

package server

import "net/http"

const IsDevBuild = false

func RegisterDev(*http.ServeMux, Deps, func(http.HandlerFunc) http.HandlerFunc) {}
