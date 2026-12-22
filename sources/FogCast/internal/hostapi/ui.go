package hostapi

import (
	"net/http"
)

const uiHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>FogCast</title>
</head>
<body>
<h1>FogCast Host API</h1>
<p>The FogCast host API is running. Use Tenfoot for the interactive UI.</p>
<ul>
<li><a href="/monitor">/monitor</a></li>
<li><a href="/api/v1/health">/api/v1/health</a></li>
<li><a href="/api/v1/status">/api/v1/status</a></li>
</ul>
</body>
</html>
`

func UIHTMLForTest() string { return uiHTML }

func UIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(uiHTML))
	})
}
