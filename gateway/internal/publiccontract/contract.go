package publiccontract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
)

// Parameter 是请求示例中的一个查询参数。
type Parameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Request 是公共 API 的一个请求示例；Sample 非空时，对应名称的真实响应示例由显式生成入口写出。
type Request struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   []Parameter       `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Sample  string            `json:"sample,omitempty"`
}

// Contract 是手维护的公共请求清单；响应与帧的形状由 SchemaDocuments 声明。
type Contract struct {
	SchemaVersion int       `json:"schema_version"`
	Requests      []Request `json:"requests"`
}

func DefaultPath() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "contracts", "public_v1", "api.json")
}

func LoadDefault() (Contract, error) {
	return Load(DefaultPath())
}

func Load(path string) (Contract, error) {
	content, err := fileio.ReadFile(filepath.Dir(path), filepath.Base(path))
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
