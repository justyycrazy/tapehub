package docgen

import (
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func operationDocumentBlocks(root string) (map[string]string, error) {
	blocks := map[string]string{}
	credentials := config.CredentialEnvironments()
	slices.SortFunc(credentials, func(left, right config.ProviderCredentialEnvironment) int {
		return strings.Compare(left.Provider, right.Provider)
	})
	rows := [][]string{}
	for _, credential := range credentials {
		variables := make([]string, 0, len(credential.Variables))
		for _, variable := range credential.Variables {
			variables = append(variables, "`"+variable+"`")
		}
		rows = append(rows, []string{credential.Provider, strings.Join(variables, "、")})
	}
	blocks["provider-credentials"] = table([]string{"Provider", "必需变量"}, rows)

	settings, err := config.LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		return nil, err
	}
	// 环境变量表与加载器读的是同一张声明表，这里只负责排序与渲染。
	variables := config.EnvironmentDefaults(settings)
	slices.SortFunc(variables, func(left, right config.EnvironmentDefault) int {
		return strings.Compare(left.Name, right.Name)
	})
	rows = [][]string{}
	for _, variable := range variables {
		value := variable.Default
		if value == "" {
			value = "空"
		} else {
			value = "`" + value + "`"
		}
		rows = append(rows, []string{"`" + variable.Name + "`", value, variable.Description})
	}
	blocks["environment-defaults"] = table([]string{"变量", "默认", "说明"}, rows)

	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, entry := range routing.Defaults {
		rows = append(rows, []string{
			string(entry.Match.DataType), entry.Match.Market, string(entry.Match.AssetType), strings.Join(entry.Order, ", "),
		})
	}
	blocks["routing-defaults"] = table([]string{"data_type", "market", "asset_type", "order"}, rows)
	return blocks, nil
}
