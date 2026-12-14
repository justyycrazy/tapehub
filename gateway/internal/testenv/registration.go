package testenv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

// RegistrationPayload 按当前 manifest 构造远程 adapter 注册请求。
func (e *Environment) RegistrationPayload(provider, instanceID string) (map[string]any, error) {
	manifest, err := providers.LoadManifest(configs.FS, "providers/"+provider+".yaml")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"provider": provider, "instance_id": instanceID, "base_url": e.AdapterURLs[provider], "protocol_version": "adapter_v1",
		"manifest_digest": contract.ManifestDigest(manifest),
	}, nil
}

// RegisterAdapter 注册一个远程 adapter 并返回会话标识。
func (e *Environment) RegisterAdapter(serverURL string, client *http.Client, provider, instanceID string) (string, error) {
	payload, err := e.RegistrationPayload(provider, instanceID)
	if err != nil {
		return "", err
	}
	content, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequest(http.MethodPost, serverURL+"/internal/v1/adapters/register", bytes.NewReader(content))
	if err != nil {
		return "", err
	}
	request.Header.Set("X-Adapter-Token", e.Settings.AdapterRegistrationToken)
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() {
		// 关闭错误不覆盖注册结果。
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return "", fmt.Errorf("register %s: status=%d body=%s", provider, response.StatusCode, body)
	}
	var registered struct {
		RegistrationID string `json:"registration_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&registered); err != nil {
		return "", fmt.Errorf("register %s: %w", provider, err)
	}
	if registered.RegistrationID == "" {
		return "", fmt.Errorf("register %s: empty registration_id", provider)
	}
	return registered.RegistrationID, nil
}
