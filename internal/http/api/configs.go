package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"thetherian/internal/library"
)

func (h *Handler) registerLibraryConfigs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/library/configs", h.listLibraryConfigs)
	mux.HandleFunc("POST /api/library/configs/{name}/versions", h.createLibraryConfigVersion)
	mux.HandleFunc("GET /api/library/configs/{name}/versions/{version}", h.getLibraryConfigVersion)
}

func (h *Handler) listLibraryConfigs(response http.ResponseWriter, request *http.Request) {
	items, err := h.libraryStore().ListConfigs(request.Context())
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, items)
}

func (h *Handler) createLibraryConfigVersion(response http.ResponseWriter, request *http.Request) {
	content, err := io.ReadAll(http.MaxBytesReader(response, request.Body, 6*library.MaxConfigBytes+4096))
	if err != nil {
		http.Error(response, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	var input struct {
		Content  *string `json:"content"`
		Filename *string `json:"filename"`
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(content) || decoder.Decode(&input) != nil || input.Content == nil {
		http.Error(response, "invalid JSON or missing content", http.StatusBadRequest)
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		http.Error(response, "invalid JSON", http.StatusBadRequest)
		return
	}
	filename := request.PathValue("name")
	if input.Filename != nil {
		filename = *input.Filename
	}
	config, created, err := h.libraryStore().CreateConfigVersionWithFilename(request.Context(), request.PathValue("name"), filename, *input.Content)
	var validation *library.ValidationError
	if errors.As(err, &validation) {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	jsonResponse(response, status, config)
}

func (h *Handler) getLibraryConfigVersion(response http.ResponseWriter, request *http.Request) {
	version, err := strconv.Atoi(request.PathValue("version"))
	if err != nil || version < 1 {
		http.Error(response, "positive version required", http.StatusBadRequest)
		return
	}
	config, err := h.libraryStore().GetConfig(request.Context(), request.PathValue("name"), version)
	var validation *library.ValidationError
	if errors.As(err, &validation) {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, library.ErrNotFound) {
		http.Error(response, "config not found", http.StatusNotFound)
		return
	}
	if err != nil {
		serverError(response, err)
		return
	}
	jsonResponse(response, http.StatusOK, config)
}
