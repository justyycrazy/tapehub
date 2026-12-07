// Package publiccontract 读取公共 API 的版本化请求与流帧契约。
package publiccontract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Parameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Request struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   []Parameter       `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Sample  string            `json:"sample,omitempty"`
}

type StreamEvent struct {
	Event  string   `json:"event"`
	Fields []string `json:"fields"`
}

type Contract struct {
	SchemaVersion int           `json:"schema_version"`
	Requests      []Request     `json:"requests"`
	StreamEvents  []StreamEvent `json:"stream_events"`
}

func DefaultPath() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "contracts", "public_v1", "api.json")
}

func LoadDefault() (Contract, error) {
	return Load(DefaultPath())
}

func Load(path string) (Contract, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Contract{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var contract Contract
	if err := decoder.Decode(&contract); err != nil {
		return Contract{}, fmt.Errorf("decode public contract: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Contract{}, fmt.Errorf("decode public contract: multiple JSON values")
	}
	if err := contract.Validate(); err != nil {
		return Contract{}, fmt.Errorf("validate public contract: %w", err)
	}
	return contract, nil
}

func (c Contract) Validate() error {
	if c.SchemaVersion != 1 {
		return fmt.Errorf("schema_version must be 1")
	}
	if len(c.Requests) == 0 {
		return fmt.Errorf("requests must not be empty")
	}
	requestNames := map[string]bool{}
	for index, request := range c.Requests {
		if request.Name == "" {
			return fmt.Errorf("requests[%d].name must not be empty", index)
		}
		if requestNames[request.Name] {
			return fmt.Errorf("duplicate request %q", request.Name)
		}
		requestNames[request.Name] = true
		if request.Method != http.MethodGet {
			return fmt.Errorf("request %q method must be GET", request.Name)
		}
		if !strings.HasPrefix(request.Path, "/") || strings.ContainsAny(request.Path, "?#") {
			return fmt.Errorf("request %q path must be an absolute path without query or fragment", request.Name)
		}
		parameters := map[string]bool{}
		for _, parameter := range request.Query {
			if parameter.Name == "" {
				return fmt.Errorf("request %q has an empty query name", request.Name)
			}
			if parameters[parameter.Name] {
				return fmt.Errorf("request %q has duplicate query %q", request.Name, parameter.Name)
			}
			parameters[parameter.Name] = true
		}
		for name, value := range request.Headers {
			if strings.TrimSpace(name) == "" || strings.TrimSpace(value) == "" {
				return fmt.Errorf("request %q has an empty header", request.Name)
			}
		}
		if strings.ContainsAny(request.Sample, `/\\`) {
			return fmt.Errorf("request %q has an invalid sample name", request.Name)
		}
	}
	eventNames := map[string]bool{}
	for index, event := range c.StreamEvents {
		if event.Event == "" {
			return fmt.Errorf("stream_events[%d].event must not be empty", index)
		}
		if eventNames[event.Event] {
			return fmt.Errorf("duplicate stream event %q", event.Event)
		}
		eventNames[event.Event] = true
		if len(event.Fields) == 0 {
			return fmt.Errorf("stream event %q fields must not be empty", event.Event)
		}
		fields := map[string]bool{}
		for _, field := range event.Fields {
			if field == "" || fields[field] {
				return fmt.Errorf("stream event %q has an empty or duplicate field %q", event.Event, field)
			}
			fields[field] = true
		}
	}
	return nil
}

func (c Contract) Request(name string) (Request, bool) {
	for _, request := range c.Requests {
		if request.Name == name {
			return request, true
		}
	}
	return Request{}, false
}

func (r Request) Values() url.Values {
	values := make(url.Values, len(r.Query))
	for _, parameter := range r.Query {
		values.Add(parameter.Name, parameter.Value)
	}
	return values
}

func (r Request) RequestURI() string {
	parts := make([]string, 0, len(r.Query))
	for _, parameter := range r.Query {
		parts = append(parts, url.QueryEscape(parameter.Name)+"="+url.QueryEscape(parameter.Value))
	}
	if len(parts) == 0 {
		return r.Path
	}
	return r.Path + "?" + strings.Join(parts, "&")
}
