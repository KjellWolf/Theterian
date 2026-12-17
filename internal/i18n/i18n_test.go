package i18n

import (
	"testing"
	"testing/fstest"
)

func TestEmbeddedLocalesLoad(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if !catalog.Has(DefaultCode) || !catalog.Has("de_DE") {
		t.Fatalf("expected en_US and de_DE, got %v", catalog.Languages())
	}
	if first := catalog.Languages()[0].Code; first != DefaultCode {
		t.Fatalf("default language must be listed first, got %s", first)
	}
}

func TestGermanTranslationIsComplete(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	english := catalog.languages[DefaultCode].Messages
	german := catalog.languages["de_DE"].Messages
	for key := range english {
		if german[key] == "" {
			t.Errorf("de_DE is missing key %s", key)
		}
	}
	for key := range german {
		if _, ok := english[key]; !ok {
			t.Errorf("de_DE has key %s that en_US does not define", key)
		}
	}
}

func TestTranslatorUsesRequestedLanguage(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	german := catalog.Translator("de_DE")
	if german.Tag() != "de-DE" || german.T("nav.tasks") != "Taskverwaltung" {
		t.Fatalf("unexpected German translator: %s %s", german.Tag(), german.T("nav.tasks"))
	}
	english := catalog.Translator(DefaultCode)
	if english.T("nav.tasks") != "Task management" {
		t.Fatalf("unexpected English text: %s", english.T("nav.tasks"))
	}
}

func TestUnknownCodeUsesDefault(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if code := catalog.Translator("xx_XX").Code(); code != DefaultCode {
		t.Fatalf("unknown code resolved to %s", code)
	}
}

func TestMissingKeyFallsBackToEnglish(t *testing.T) {
	files := fstest.MapFS{
		"locales/en_US.locale": {Data: []byte("name: English\ntag: en-US\nmessages:\n  hello: Hello\n  bye: Bye\n")},
		"locales/fr_FR.locale": {Data: []byte("name: Francais\ntag: fr-FR\nmessages:\n  hello: Bonjour\n")},
	}
	catalog, err := loadFS(files, "locales")
	if err != nil {
		t.Fatal(err)
	}
	translator := catalog.Translator("fr_FR")
	if translator.T("hello") != "Bonjour" {
		t.Fatalf("translated key not used: %s", translator.T("hello"))
	}
	if translator.T("bye") != "Bye" {
		t.Fatalf("missing key did not fall back to English: %s", translator.T("bye"))
	}
	if translator.T("unknown.key") != "unknown.key" {
		t.Fatalf("unknown key should return the key itself")
	}
}

func TestRejectsInvalidLocales(t *testing.T) {
	valid := "name: English\ntag: en-US\nmessages:\n  hello: Hello\n"
	cases := map[string]fstest.MapFS{
		"missing default": {
			"locales/de_DE.locale": {Data: []byte("name: Deutsch\ntag: de-DE\nmessages:\n  hello: Hallo\n")},
		},
		"unknown field": {
			"locales/en_US.locale": {Data: []byte(valid + "colour: red\n")},
		},
		"bad file name": {
			"locales/english.locale": {Data: []byte(valid)},
		},
		"no messages": {
			"locales/en_US.locale": {Data: []byte("name: English\ntag: en-US\n")},
		},
	}
	for name, files := range cases {
		if _, err := loadFS(files, "locales"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
