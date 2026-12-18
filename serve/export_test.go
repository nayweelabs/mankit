package serve

import "net/http"

// FileName lets the external tests name a record file as the server does.
var FileName = fileName

// HandlerLogging is Handler for a detached server logging to logPath, as serve builds it, so a test streams a log of its own.
func (a App) HandlerLogging(site Site, logPath string) (http.Handler, error) {
	return a.handler(site, nil, nil, logPath)
}
