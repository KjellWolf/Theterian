package auth

import (
	"encoding/json"
	"errors"
	"html/template"
	"mime"
	"net/http"
	"strings"
)

const browserBodyLimit = 8 << 10

var browserPage = template.Must(template.New("auth").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{if .Setup}}Setup{{else}}Sign in{{end}} | Thetherian</title>
<style>
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:24px;color:#e6ecf7;background:#0b1120;font:15px/1.5 system-ui,sans-serif}main{width:min(100%,400px)}.brand{font-weight:700;color:#5fd6b5}h1{font-size:30px;margin:20px 0 8px}p{color:#8b99b8}form{display:grid;gap:16px;margin-top:24px}label{display:grid;gap:6px}input{width:100%;padding:11px;border:1px solid #22304a;border-radius:6px;background:#0b1322;color:#e6ecf7;font:inherit}input:focus{outline:2px solid #5fd6b5}button{padding:11px;border:1px solid #2e8a70;border-radius:6px;background:#163b35;color:#c9f5e5;font:inherit;cursor:pointer}a{color:#7ce8c8}.error{color:#f4b8ad}
</style></head><body><main><div class="brand">Thetherian</div><h1>{{if .Setup}}Create administrator{{else}}Sign in{{end}}</h1>
{{if .Error}}<p class="error" role="alert">Unable to complete the request. Check your details and try again.</p>{{end}}
<form method="post" action="{{if .Setup}}/_auth/setup{{else}}/_auth/login{{end}}">
{{if .Setup}}<label>Setup token<input name="token" type="password" autocomplete="off" required></label>{{end}}
<label>Username<input name="username" autocomplete="username" maxlength="128" required></label>
<label>Password<input name="password" type="password" autocomplete="{{if .Setup}}new-password{{else}}current-password{{end}}" {{if .Setup}}minlength="12"{{end}} maxlength="1024" required></label>
<button type="submit">{{if .Setup}}Create administrator{{else}}Sign in{{end}}</button></form>
<p>{{if .Setup}}<a href="/_auth/login">Sign in</a>{{else}}<a href="/_auth/setup">Set up administrator</a>{{end}}</p></main></body></html>`))

// BrowserHandler protects a browser-only handler. All requests must reach it
// over TLS. Do not wrap agent listeners.
// The reserved /_auth/ paths must not be used by the wrapped handler.
func (auth *Auth) BrowserHandler(next http.Handler) http.Handler {
	return auth.browserHandler(next, false)
}

// ProxyBrowserHandler is for a separate HTTP listener reachable only by a
// trusted HTTPS-terminating reverse proxy. The proxy must preserve the public
// Host and prevent direct access; forwarded headers are never trusted. Do not
// wrap agent listeners. The reserved /_auth/ paths belong to this handler.
func (auth *Auth) ProxyBrowserHandler(next http.Handler) http.Handler {
	return auth.browserHandler(next, true)
}

func (auth *Auth) browserHandler(next http.Handler, proxy bool) http.Handler {
	protected := auth.Protect(next)
	protectedCSRF := auth.Protect(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		token, err := auth.CSRFToken(request)
		if err != nil {
			http.Error(response, "Request failed", http.StatusInternalServerError)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(map[string]string{"token": token})
	}))
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("X-Content-Type-Options", "nosniff")
		_, allowed := auth.origins["https://"+request.Host]
		if (request.TLS == nil) != proxy || !allowed {
			http.Error(response, "Request failed", http.StatusForbidden)
			return
		}
		switch request.URL.Path {
		case "/_auth/login", "/_auth/setup":
			auth.browserForm(response, request, request.URL.Path == "/_auth/setup")
		case "/_auth/csrf":
			protectedCSRF.ServeHTTP(response, request)
		case "/_auth/logout":
			if request.Method != http.MethodPost {
				http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if err := auth.Logout(response, request); err != nil {
				browserError(response, err)
				return
			}
			response.WriteHeader(http.StatusNoContent)
		case "/_auth/password":
			auth.changePassword(response, request)
		default:
			if strings.HasPrefix(request.URL.Path, "/_auth/") {
				http.NotFound(response, request)
				return
			}
			if request.Method == http.MethodGet && strings.Contains(request.Header.Get("Accept"), "text/html") && errors.Is(auth.authenticated(request), ErrUnauthorized) {
				http.Redirect(response, request, "/_auth/login", http.StatusSeeOther)
				return
			}
			protected.ServeHTTP(response, request)
		}
	})
}

func (auth *Auth) changePassword(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, browserBodyLimit)
	var input struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	decoder := json.NewDecoder(request.Body)
	if err := decoder.Decode(&input); err != nil {
		http.Error(response, "Invalid request", http.StatusBadRequest)
		return
	}
	if err := auth.ChangePassword(request, input.CurrentPassword, input.NewPassword); err != nil {
		browserError(response, err)
		return
	}
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(http.StatusNoContent)
}

func (auth *Auth) browserForm(response http.ResponseWriter, request *http.Request, setup bool) {
	response.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	response.Header().Set("Referrer-Policy", "same-origin")
	if request.URL.RawQuery != "" {
		http.Error(response, "Request failed", http.StatusBadRequest)
		return
	}
	if request.Method == http.MethodGet {
		renderBrowserPage(response, setup, false, http.StatusOK)
		return
	}
	if request.Method != http.MethodPost {
		http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := auth.ValidateOrigin(request); err != nil {
		browserError(response, err)
		return
	}
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		renderBrowserPage(response, setup, true, http.StatusBadRequest)
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, browserBodyLimit)
	if err := request.ParseForm(); err != nil || len(request.PostForm["username"]) != 1 || len(request.PostForm["password"]) != 1 || (setup && len(request.PostForm["token"]) != 1) {
		renderBrowserPage(response, setup, true, http.StatusBadRequest)
		return
	}
	if setup {
		err = auth.Setup(request.Context(), request.PostForm.Get("token"), request.PostForm.Get("username"), request.PostForm.Get("password"))
	} else {
		err = auth.Login(response, request, request.PostForm.Get("username"), request.PostForm.Get("password"))
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrRateLimited) {
			status = http.StatusTooManyRequests
		} else if !errors.Is(err, ErrUnauthorized) && !errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrAlreadySetup) && !errors.Is(err, ErrForbidden) {
			status = http.StatusInternalServerError
		}
		renderBrowserPage(response, setup, true, status)
		return
	}
	if setup {
		http.Redirect(response, request, "/_auth/login", http.StatusSeeOther)
		return
	}
	http.Redirect(response, request, "/", http.StatusSeeOther)
}

func renderBrowserPage(response http.ResponseWriter, setup, failed bool, status int) {
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.WriteHeader(status)
	_ = browserPage.Execute(response, struct{ Setup, Error bool }{setup, failed})
}

func browserError(response http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, ErrUnauthorized) {
		status = http.StatusUnauthorized
	} else if errors.Is(err, ErrForbidden) {
		status = http.StatusForbidden
	} else if errors.Is(err, ErrRateLimited) {
		status = http.StatusTooManyRequests
	} else if errors.Is(err, ErrInvalidInput) {
		status = http.StatusBadRequest
	}
	http.Error(response, "Request failed", status)
}
