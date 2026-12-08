package docgen

import (
	"slices"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
)

// 加载器读取的每个环境变量都必须有文档行，文档表也不能留加载器已不读取的变量。
func TestEnvironmentTableCoversLoader(t *testing.T) {
	asked := map[string]bool{}
	settings, err := config.LoadFromLookup(func(name string) (string, bool) {
		asked[name] = true
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	defaults := environmentDefaults(settings)
	documented := map[string]bool{}
	for name := range defaults {
		documented[name] = true
	}
	for _, credential := range config.CredentialEnvironments() {
		for _, name := range credential.Variables {
			documented[name] = true
		}
	}
	for name := range environmentDescriptions {
		if _, ok := defaults[name]; !ok {
			t.Errorf("环境变量说明包含表外的变量 %s", name)
		}
	}
	var missing, stale []string
	for name := range asked {
		if !documented[name] {
			missing = append(missing, name)
		}
	}
	for name := range documented {
		if !asked[name] {
			stale = append(stale, name)
		}
	}
	slices.Sort(missing)
	slices.Sort(stale)
	if len(missing) > 0 {
		t.Errorf("加载器读取但文档表没有的变量: %v", missing)
	}
	if len(stale) > 0 {
		t.Errorf("文档表有但加载器不读取的变量: %v", stale)
	}
}
