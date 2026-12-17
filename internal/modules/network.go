package modules

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func init() {
	register("get_url", getURLModule{})
	register("uri", uriModule{})
}

func newHash(algorithm string) (hash.Hash, error) {
	switch strings.ToLower(algorithm) {
	case "sha256":
		return sha256.New(), nil
	case "sha512":
		return sha512.New(), nil
	case "sha1":
		return sha1.New(), nil
	case "md5":
		return md5.New(), nil
	}
	return nil, fmt.Errorf("Prüfsummenalgorithmus %q wird nicht unterstützt", algorithm)
}

func digest(algorithm string, data []byte) (string, error) {
	h, err := newHash(algorithm)
	if err != nil {
		return "", err
	}
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func parseChecksum(value string) (string, string, error) {
	algorithm, sum, found := strings.Cut(value, ":")
	if !found || sum == "" {
		return "", "", errors.New("checksum muss das Format algorithmus:wert haben")
	}
	if _, err := newHash(algorithm); err != nil {
		return "", "", err
	}
	return strings.ToLower(algorithm), strings.ToLower(sum), nil
}

type httpOptions struct {
	headers  map[string]string
	username string
	password string
	timeout  int
	insecure bool
}

func httpOptionsFrom(args map[string]any) (httpOptions, error) {
	timeout, err := number(args, "timeout", 30)
	if err != nil {
		return httpOptions{}, err
	}
	headers := map[string]string{}
	if values, ok := args["headers"].(map[string]any); ok {
		for key, value := range values {
			headers[key] = fmt.Sprint(value)
		}
	}
	return httpOptions{
		headers:  headers,
		username: text(args, "url_username"),
		password: text(args, "url_password"),
		timeout:  timeout,
		insecure: !boolean(args, "validate_certs", true),
	}, nil
}

func doRequest(method, target string, body io.Reader, contentType string, opts httpOptions) (*http.Response, []byte, error) {
	request, err := http.NewRequest(method, target, body)
	if err != nil {
		return nil, nil, err
	}
	for key, value := range opts.headers {
		request.Header.Set(key, value)
	}
	if contentType != "" && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", contentType)
	}
	if opts.username != "" {
		request.SetBasicAuth(opts.username, opts.password)
	}
	client := &http.Client{Timeout: time.Duration(opts.timeout) * time.Second}
	if opts.insecure {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = insecureTLS()
		client.Transport = transport
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	return response, content, err
}

type getURLModule struct{}

func (getURLModule) Validate(args map[string]any) error {
	if err := requireText(args, "url", "dest"); err != nil {
		return err
	}
	if checksum := text(args, "checksum"); checksum != "" {
		if _, _, err := parseChecksum(checksum); err != nil {
			return err
		}
	}
	if _, err := httpOptionsFrom(args); err != nil {
		return err
	}
	return nil
}

func (getURLModule) Run(_ *Env, args map[string]any) (Result, error) {
	source := text(args, "url")
	dest := text(args, "dest")
	algorithm, expected := "", ""
	if checksum := text(args, "checksum"); checksum != "" {
		var err error
		algorithm, expected, err = parseChecksum(checksum)
		if err != nil {
			return Result{}, err
		}
	}
	previous, exists, err := readOptional(dest)
	if err != nil {
		return Result{}, err
	}
	if exists {
		if expected != "" {
			if sum, err := digest(algorithm, previous); err == nil && sum == expected {
				return unchangedFile(dest, args)
			}
		} else if !boolean(args, "force", false) {
			return unchangedFile(dest, args)
		}
	}
	opts, err := httpOptionsFrom(args)
	if err != nil {
		return Result{}, err
	}
	response, body, err := doRequest(http.MethodGet, source, nil, "", opts)
	if err != nil {
		return Result{}, err
	}
	if response.StatusCode >= 400 {
		return Result{}, fmt.Errorf("HTTP-Statuscode %d beim Laden von %s", response.StatusCode, source)
	}
	if expected != "" {
		sum, err := digest(algorithm, body)
		if err != nil {
			return Result{}, err
		}
		if sum != expected {
			return Result{}, fmt.Errorf("Prüfsumme stimmt nicht überein: erwartet %s, erhalten %s", expected, sum)
		}
	}
	if exists && bytes.Equal(previous, body) {
		return unchangedFile(dest, args)
	}
	if err := storeFile(dest, previous, exists, body, args); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Data: map[string]any{"dest": dest, "status_code": response.StatusCode}}, nil
}

func unchangedFile(path string, args map[string]any) (Result, error) {
	changed, err := applyOwnership(path, args)
	return Result{Changed: changed}, err
}

type uriModule struct{}

func (uriModule) Validate(args map[string]any) error {
	if err := requireText(args, "url"); err != nil {
		return err
	}
	if _, err := choice(args, "body_format", "raw", "raw", "json", "form-urlencoded"); err != nil {
		return err
	}
	if _, err := statusCodes(args); err != nil {
		return err
	}
	if _, err := httpOptionsFrom(args); err != nil {
		return err
	}
	return nil
}

func (uriModule) Run(_ *Env, args map[string]any) (Result, error) {
	method := strings.ToUpper(firstText(args, "method"))
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	contentType := ""
	if has(args, "body") {
		format, err := choice(args, "body_format", "raw", "raw", "json", "form-urlencoded")
		if err != nil {
			return Result{}, err
		}
		payload, kind, err := encodeBody(args["body"], format)
		if err != nil {
			return Result{}, err
		}
		body = strings.NewReader(payload)
		contentType = kind
	}
	opts, err := httpOptionsFrom(args)
	if err != nil {
		return Result{}, err
	}
	target := text(args, "url")
	response, content, err := doRequest(method, target, body, contentType, opts)
	if err != nil {
		return Result{}, err
	}
	codes, err := statusCodes(args)
	if err != nil {
		return Result{}, err
	}
	if !containsInt(codes, response.StatusCode) {
		return Result{}, fmt.Errorf("HTTP-Statuscode %d nicht erwartet (erwartet: %v)", response.StatusCode, codes)
	}
	data := map[string]any{
		"status":  response.StatusCode,
		"url":     target,
		"headers": flattenHeaders(response.Header),
	}
	if boolean(args, "return_content", false) {
		data["content"] = string(content)
	}
	var parsed any
	if strings.Contains(response.Header.Get("Content-Type"), "json") && json.Unmarshal(content, &parsed) == nil {
		data["json"] = parsed
	}
	return Result{Changed: method != http.MethodGet && method != http.MethodHead, Data: data}, nil
}

func insecureTLS() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true}
}

func encodeBody(value any, format string) (string, string, error) {
	if s, ok := value.(string); ok && format != "json" {
		if format == "form-urlencoded" {
			return s, "application/x-www-form-urlencoded", nil
		}
		return s, "", nil
	}
	if format == "form-urlencoded" {
		form := url.Values{}
		if values, ok := value.(map[string]any); ok {
			for key, item := range values {
				form.Set(key, fmt.Sprint(item))
			}
		}
		return form.Encode(), "application/x-www-form-urlencoded", nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", "", err
	}
	return string(data), "application/json", nil
}

func statusCodes(args map[string]any) ([]int, error) {
	value, ok := args["status_code"]
	if !ok || value == nil {
		return []int{200}, nil
	}
	items, ok := value.([]any)
	if !ok {
		items = []any{value}
	}
	codes := make([]int, 0, len(items))
	for _, item := range items {
		code, err := strconv.Atoi(fmt.Sprint(item))
		if err != nil {
			return nil, fmt.Errorf("ungültiger status_code: %v", item)
		}
		codes = append(codes, code)
	}
	return codes, nil
}

func containsInt(values []int, wanted int) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func flattenHeaders(header http.Header) map[string]any {
	result := map[string]any{}
	for key, values := range header {
		result[strings.ToLower(key)] = strings.Join(values, ", ")
	}
	return result
}
