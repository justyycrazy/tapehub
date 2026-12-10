package providers

// Fact 是 Provider 发布到文档的实现事实（上限、映射与白名单）：取值直接引用实现里的同一份声明，
// 由 tools/docgen 渲染成表，文档不另手抄。Unit 只用于给数值补充单位。
type Fact struct {
	Label string
	Value any
	Unit  string
}
