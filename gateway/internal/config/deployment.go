package config

// ProviderCredentialEnvironment 是一个 Provider 的凭据环境变量声明，不包含凭据值。
type ProviderCredentialEnvironment struct {
	Provider  string
	Variables []string
}

// CredentialEnvironments 从 credentialDefinitions 派生只读部署元数据。
func CredentialEnvironments() []ProviderCredentialEnvironment {
	indexes := map[string]int{}
	result := []ProviderCredentialEnvironment{}
	for _, definition := range credentialDefinitions {
		index, ok := indexes[definition.provider]
		if !ok {
			index = len(result)
			indexes[definition.provider] = index
			result = append(result, ProviderCredentialEnvironment{Provider: definition.provider})
		}
		result[index].Variables = append(result[index].Variables, "TAPEHUB_"+definition.environment)
	}
	return result
}

// EnvironmentDefault 是运维文档环境变量表的一行。
type EnvironmentDefault struct {
	Name        string
	Default     string
	Description string
}

// EnvironmentDefaults 按声明顺序返回每个普通环境变量的名称、默认值与说明。
func EnvironmentDefaults(settings Settings) []EnvironmentDefault {
	result := make([]EnvironmentDefault, 0, len(settingDefinitions))
	for _, definition := range settingDefinitions {
		result = append(result, EnvironmentDefault{
			Name:        "TAPEHUB_" + definition.environment,
			Default:     definition.defaultValue(settings),
			Description: definition.description,
		})
	}
	return result
}
