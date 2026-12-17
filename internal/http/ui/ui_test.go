package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"thetherian/internal/i18n"
)

func TestPagesRender(t *testing.T) {
	handler := Handler(nil)
	for route := range pages {
		request := httptest.NewRequest(http.MethodGet, route, nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", route, recorder.Code, recorder.Body.String())
		}
	}
}

func TestLibraryPageContainsNavigation(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/library", nil)
	recorder := httptest.NewRecorder()
	Handler(nil).ServeHTTP(recorder, request)
	body := recorder.Body.String()
	if !strings.Contains(body, `href="/library"`) || !strings.Contains(body, "<title>Runbook management | Thetherian</title>") {
		t.Fatalf("runbook management without navigation or title")
	}
}

func TestTasksPageContainsNavigationAndCalendar(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	recorder := httptest.NewRecorder()
	Handler(nil).ServeHTTP(recorder, request)
	body := recorder.Body.String()
	if !strings.Contains(body, `href="/tasks"`) || !strings.Contains(body, "<title>Task management | Thetherian</title>") {
		t.Fatalf("task management without navigation or title")
	}
	if !strings.Contains(body, `id="calendar-grid"`) || !strings.Contains(body, `id="filter-once" checked`) || !strings.Contains(body, `id="filter-recurring" checked`) {
		t.Fatalf("Taskverwaltung ohne Kalender oder Standardfilter")
	}
	if strings.Contains(body, "{{") {
		t.Fatalf("task management contains unresolved template brackets")
	}
}

// TestTemplateKeysExistInEnglish checks that every translation key used in a template exists in en_US.
func TestTemplateKeysExistInEnglish(t *testing.T) {
	catalog, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	messages := catalog.Translator(i18n.DefaultCode).Messages()
	pattern := regexp.MustCompile(`\{\{\s*T\s+"([^"]+)"|\bt\(\s*['"]([a-z_.]+)['"]`)
	entries, err := fs.ReadDir(files, "templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(files, "templates/"+entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(data), -1) {
			key := match[1]
			if key == "" {
				key = match[2]
			}
			if _, ok := messages[key]; !ok {
				t.Errorf("%s: missing message key %q", entry.Name(), key)
			}
		}
	}
}
