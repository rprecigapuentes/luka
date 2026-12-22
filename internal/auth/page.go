package auth

import (
	"html/template"
	"net/http"
)

type consentView struct {
	ClientHost   string
	ClientName   string
	RedirectHost string
	Scopes       []string
	Form         string
	Error        string
}

var consentTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Luka: allow access</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:30rem;margin:3rem auto;padding:0 1rem}
dl{background:#f4f4f5;padding:1rem;border-radius:.5rem}dt{font-weight:600}dd{margin:0 0 .75rem}
input[type=password]{width:100%;padding:.5rem;font-size:1rem;box-sizing:border-box}
button{padding:.6rem 1.2rem;font-size:1rem;margin-right:.5rem}.err{color:#b00020}</style></head>
<body><h1>Allow access to Luka?</h1>
<dl><dt>Application at</dt><dd>{{.ClientHost}}</dd>
<dt>Returns you to</dt><dd>{{.RedirectHost}}</dd>
<dt>Permissions</dt><dd>{{range .Scopes}}<code>{{.}}</code> {{end}}</dd></dl>
{{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
<form method="post" action="/authorize">
<input type="hidden" name="form" value="{{.Form}}">
<p><label>Owner password<br><input type="password" name="password" autocomplete="current-password" autofocus></label></p>
<button type="submit" name="decision" value="allow">Allow</button>
<button type="submit" name="decision" value="deny">Deny</button>
</form></body></html>`))

var errorTmpl = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Luka</title></head>
<body style="font:16px/1.5 system-ui,sans-serif;max-width:30rem;margin:3rem auto;padding:0 1rem">
<h1>Luka</h1><p>{{.}}</p></body></html>`))

func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
}

func (s *Server) renderConsent(w http.ResponseWriter, status int, v consentView) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = consentTmpl.Execute(w, v)
}

func errorPage(w http.ResponseWriter, status int, msg string) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = errorTmpl.Execute(w, msg)
}
