package provider

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

type Script struct {
	Name    string
	Source  string
	BaseURL string
	Models  map[string]any
}

type ScriptRuntime struct {
	mu      sync.RWMutex
	scripts map[string]Script
	client  *http.Client
}

func NewScriptRuntime(scripts []Script) *ScriptRuntime {
	byName := make(map[string]Script, len(scripts))
	for _, script := range scripts {
		if script.Name != "" {
			byName[script.Name] = script
		}
	}
	return &ScriptRuntime{
		scripts: byName,
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

// Reload reloads all provider scripts and models from dir at runtime.
func (r *ScriptRuntime) Reload(dir string) error {
	scripts, err := LoadScripts(dir)
	if err != nil {
		return err
	}
	byName := make(map[string]Script, len(scripts))
	for _, script := range scripts {
		if script.Name != "" {
			byName[script.Name] = script
		}
	}
	r.mu.Lock()
	r.scripts = byName
	r.mu.Unlock()
	return nil
}

func (r *ScriptRuntime) HasProvider(name string) bool {
	r.mu.RLock()
	_, ok := r.scripts[name]
	r.mu.RUnlock()
	return ok
}

func (r *ScriptRuntime) Providers(ctx context.Context) ([]Metadata, error) {
	r.mu.RLock()
	names := make([]string, 0, len(r.scripts))
	for name := range r.scripts {
		names = append(names, name)
	}
	r.mu.RUnlock()

	out := make([]Metadata, 0, len(names))
	for _, name := range names {
		meta, err := r.Metadata(ctx, name)
		if err != nil {
			return nil, err
		}
		out = append(out, meta)
	}
	return out, nil
}

func (r *ScriptRuntime) Metadata(ctx context.Context, name string) (Metadata, error) {
	var meta Metadata
	if err := r.call(ctx, name, "metadata", nil, &meta); err != nil {
		return Metadata{}, err
	}
	if meta.Provider == "" {
		meta.Provider = name
	}
	return meta, nil
}

func (r *ScriptRuntime) Channels(ctx context.Context, name string) ([]Channel, error) {
	var channels []Channel
	if err := r.call(ctx, name, "channels", map[string]any{}, &channels); err != nil {
		return nil, err
	}
	return channels, nil
}

func (r *ScriptRuntime) ChannelSchedule(ctx context.Context, name string, input ChannelScheduleInput) (*Schedule, error) {
	var schedule Schedule
	if err := r.call(ctx, name, "channelSchedule", input, &schedule); err != nil {
		return nil, err
	}
	return &schedule, nil
}

func (r *ScriptRuntime) AllSchedules(ctx context.Context, name string, input AllSchedulesInput) ([]Schedule, error) {
	var schedules []Schedule
	if err := r.call(ctx, name, "allSchedules", input, &schedules); err != nil {
		return nil, err
	}
	return schedules, nil
}

func (r *ScriptRuntime) Live(ctx context.Context, name string, input LiveInput) (*StreamResult, error) {
	var stream StreamResult
	if err := r.call(ctx, name, "live", input, &stream); err != nil {
		return nil, err
	}
	return &stream, nil
}

func (r *ScriptRuntime) Replay(ctx context.Context, name string, input ReplayInput) (*StreamResult, error) {
	var stream StreamResult
	if err := r.call(ctx, name, "replay", input, &stream); err != nil {
		return nil, err
	}
	return &stream, nil
}

func (r *ScriptRuntime) Custom(ctx context.Context, name, api string, input CustomInput) (any, error) {
	var result any
	if err := r.call(ctx, name, "customApis."+api, input, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *ScriptRuntime) call(ctx context.Context, name, method string, input any, out any) error {
	r.mu.RLock()
	script, ok := r.scripts[name]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("provider %q not found", name)
	}
	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	if err := r.installContext(ctx, vm, script); err != nil {
		return err
	}
	if _, err := vm.RunString(normalizeModule(script.Source)); err != nil {
		return fmt.Errorf("load provider %q: %w", name, err)
	}
	provider := vm.Get("__provider")
	if provider == nil || goja.IsUndefined(provider) || goja.IsNull(provider) {
		return fmt.Errorf("provider %q did not export a provider object", name)
	}
	if method == "metadata" {
		return exportValue(provider.ToObject(vm).Get("metadata"), out)
	}
	if init := provider.ToObject(vm).Get("init"); init != nil && !goja.IsUndefined(init) && !goja.IsNull(init) {
		fn, ok := goja.AssertFunction(init)
		if !ok {
			return fmt.Errorf("provider %q init is not a function", name)
		}
		initRes, err := fn(provider, vm.Get("ctx"))
		if err != nil {
			return fmt.Errorf("provider %q init: %w", name, err)
		}
		if _, err := awaitPromise(vm, initRes); err != nil {
			return fmt.Errorf("provider %q init: %w", name, err)
		}
	}
	fnValue, err := dottedGet(vm, provider, method)
	if err != nil {
		return err
	}
	fn, ok := goja.AssertFunction(fnValue)
	if !ok {
		return fmt.Errorf("provider %q %s is not a function", name, method)
	}
	result, err := fn(provider, vm.Get("ctx"), vm.ToValue(input))
	if err != nil {
		return fmt.Errorf("provider %q %s: %w", name, method, err)
	}
	result, err = awaitPromise(vm, result)
	if err != nil {
		return fmt.Errorf("provider %q %s: %w", name, method, err)
	}
	return exportValue(result, out)
}

func awaitPromise(vm *goja.Runtime, value goja.Value) (goja.Value, error) {
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return value, nil
	}
	promise, ok := value.Export().(*goja.Promise)
	if !ok {
		return value, nil
	}
	if promise.State() == goja.PromiseStatePending {
		if _, err := vm.RunString("void 0"); err != nil {
			return nil, err
		}
	}
	if promise.State() == goja.PromiseStateRejected {
		return nil, fmt.Errorf("%v", promise.Result())
	}
	return promise.Result(), nil
}

func normalizeModule(source string) string {
	trimmed := strings.TrimSpace(source)
	if strings.HasPrefix(trimmed, "export default") {
		return "var __provider = " + strings.TrimSpace(strings.TrimPrefix(trimmed, "export default"))
	}
	return source + "\n;var __provider = typeof provider !== 'undefined' ? provider : (typeof module !== 'undefined' ? module.exports : (typeof exports !== 'undefined' ? exports.default : undefined));"
}

func dottedGet(vm *goja.Runtime, value goja.Value, path string) (goja.Value, error) {
	current := value
	for _, part := range strings.Split(path, ".") {
		obj := current.ToObject(vm)
		current = obj.Get(part)
		if current == nil || goja.IsUndefined(current) || goja.IsNull(current) {
			return nil, fmt.Errorf("provider method %q not found", path)
		}
	}
	return current, nil
}

func exportValue(value goja.Value, out any) error {
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil
	}
	data, err := json.Marshal(value.Export())
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return err
	}
	return nil
}

func generateTTID() string {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	var b [8]byte
	_, _ = rand.Read(b[:])
	suffix := make([]byte, 8)
	for i := range suffix {
		suffix[i] = chars[int(b[i])%len(chars)]
	}
	return fmt.Sprintf("0_%x_%s", time.Now().UnixMilli(), string(suffix))
}

func (r *ScriptRuntime) installContext(ctx context.Context, vm *goja.Runtime, script Script) error {
	models := script.Models
	if models == nil {
		models = map[string]any{}
	}
	sdk := map[string]any{
		"models":  models,
		"session": map[string]any{},
		"runtime": map[string]any{
			"now":  func() int64 { return time.Now().Unix() },
			"ttid": generateTTID,
		},
		"cache": map[string]any{},
		"log": map[string]any{
			"info": func(args ...any) {},
			"warn": func(args ...any) {},
		},
	}
	sdk["http"] = map[string]any{
		"get": func(path string, options map[string]any) (any, error) {
			return r.doHTTP(ctx, http.MethodGet, script.BaseURL, path, options)
		},
		"post": func(path string, options map[string]any) (any, error) {
			return r.doHTTP(ctx, http.MethodPost, script.BaseURL, path, options)
		},
	}
	return vm.Set("ctx", sdk)
}

func (r *ScriptRuntime) doHTTP(ctx context.Context, method, baseURL, path string, options map[string]any) (any, error) {
	endpoint, err := joinURL(baseURL, path)
	if err != nil {
		return nil, err
	}
	values := endpoint.Query()
	for key, value := range stringMap(options["query"]) {
		values.Set(key, value)
	}
	endpoint.RawQuery = values.Encode()

	var body io.Reader
	if rawBody, ok := options["body"]; ok && rawBody != nil {
		switch v := rawBody.(type) {
		case string:
			body = strings.NewReader(v)
		default:
			data, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			body = bytes.NewReader(data)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, err
	}
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	for key, value := range stringMap(options["headers"]) {
		if strings.EqualFold(key, "Accept-Encoding") || strings.EqualFold(key, "Content-Length") {
			continue
		}
		req.Header.Set(key, value)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var reader io.Reader = io.LimitReader(resp.Body, 16*1024*1024)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Encoding")), "gzip") {
		if zr, err := gzip.NewReader(reader); err == nil {
			defer zr.Close()
			reader = io.LimitReader(zr, 16*1024*1024)
		}
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		if zr, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			if uncompressed, err := io.ReadAll(io.LimitReader(zr, 16*1024*1024)); err == nil {
				data = uncompressed
			}
			_ = zr.Close()
		}
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		decoded = string(data)
	}
	return map[string]any{"status": resp.StatusCode, "headers": resp.Header, "body": decoded}, nil
}

func stringMap(value any) map[string]string {
	out := map[string]string{}
	source, ok := value.(map[string]any)
	if !ok {
		return out
	}
	for key, raw := range source {
		switch v := raw.(type) {
		case string:
			out[key] = v
		case fmt.Stringer:
			out[key] = v.String()
		default:
			out[key] = fmt.Sprint(v)
		}
	}
	return out
}

func joinURL(baseURL, rawPath string) (*url.URL, error) {
	if strings.HasPrefix(rawPath, "http://") || strings.HasPrefix(rawPath, "https://") {
		return url.Parse(rawPath)
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return nil, err
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("provider base URL is not configured")
	}
	pathURL, err := url.Parse(rawPath)
	if err != nil {
		return nil, err
	}
	return base.ResolveReference(pathURL), nil
}
