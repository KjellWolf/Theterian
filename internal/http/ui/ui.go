package ui

import (
	"database/sql"
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"

	"thetherian/internal/i18n"
)

//go:embed templates style.css logo.svg
var files embed.FS

type pageData struct {
	Title        string
	Active       string
	ContentClass string
}

type page struct {
	file         string
	title        string
	contentClass string
}

// pages maps routes to templates. title is a message key; an empty title shows only the brand name.
var pages = map[string]page{
	"/":             {file: "index.html", contentClass: "info-page"},
	"/index.html":   {file: "index.html", contentClass: "info-page"},
	"/dashboard":    {file: "dashboard.html", title: "nav.dashboard"},
	"/tasks":        {file: "tasks.html", title: "nav.tasks"},
	"/agents":       {file: "agents.html", title: "nav.agents"},
	"/library":      {file: "library.html", title: "nav.library"},
	"/settings":     {file: "settings.html", title: "nav.settings"},
	"/integrations": {file: "integrations.html", title: "nav.integrations"},
}

// parseTemplate builds the page template with translation helpers bound to one language.
func parseTemplate(fsys fs.FS, translator i18n.Translator, catalog *i18n.Catalog, pageFile string) (*template.Template, error) {
	funcs := template.FuncMap{
		"T":            translator.T,
		"Languages":    catalog.Languages,
		"LangCode":     translator.Code,
		"LangTag":      translator.Tag,
		"I18nMessages": i18nMessages(translator),
	}
	return template.New("").Funcs(funcs).ParseFS(fsys, "templates/layout.html", "templates/"+pageFile)
}

// i18nMessages returns the message catalog as a JSON object for the inline browser script.
// encoding/json escapes <, > and & so the value is safe inside a script element.
func i18nMessages(translator i18n.Translator) func() (template.JS, error) {
	return func() (template.JS, error) {
		data, err := json.Marshal(translator.Messages())
		if err != nil {
			return "", err
		}
		return template.JS(data), nil
	}
}

func renderPage(response http.ResponseWriter, request *http.Request, database *sql.DB, route string, current page) {
	catalog, err := i18n.Default()
	if err != nil {
		http.Error(response, "language files: "+err.Error(), http.StatusInternalServerError)
		return
	}
	translator := catalog.Translator(i18n.Stored(request.Context(), database))
	tmpl, err := parseTemplate(files, translator, catalog, current.file)
	if err != nil {
		http.Error(response, "template error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	title := "Thetherian"
	if current.title != "" {
		title = translator.T(current.title)
		if route != "/" && route != "/index.html" {
			title += " | Thetherian"
		}
	}
	data := pageData{Title: title, Active: route, ContentClass: current.contentClass}
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(response, "layout", data); err != nil {
		http.Error(response, "render error: "+err.Error(), http.StatusInternalServerError)
	}
}

// Handler serves the web UI. database provides the language setting; nil selects the default language.
func Handler(database *sql.DB) http.Handler {
	static := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		path := request.URL.Path
		if current, ok := pages[path]; ok {
			renderPage(response, request, database, path, current)
			return
		}
		if path == "/style.css" || path == "/logo.svg" {
			static.ServeHTTP(response, request)
			return
		}
		http.NotFound(response, request)
	})
}
