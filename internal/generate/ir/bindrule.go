package ir

import (
	"fmt"
	"sort"
	"strings"
)

// 本文件定义登录身份的「防呆规则集」。
//
// 契约里的 bind 只说明「身份取哪个字段」；真正决定「什么算合法身份」
// 的是这里的规则。规则在生成期展开成校验函数调用（见 emitter 的 z_bind.go），
// 因此拼错规则名会在 prism generate 阶段就报错，而不是等到运行时才发现没校验。
//
// 内置校验（框架侧 assembly.BindDeviceID）始终生效：
// 空身份、含不可打印字符、超长 → 登录失败。
// 下列规则在其之上追加业务语义。

// BindRules 是 bind_method 可取的全部规则名。
//
// 生成代码按规则名产出一个 checkXxx 函数（见 emitter 的 z_bind.go）。
var BindRules = map[string]string{
	"mac":    "MAC 地址：12 位十六进制，冒号或短横线分隔均可（AA:BB:CC:DD:EE:FF）",
	"uuid":   "UUID：8-4-4-4-12 十六进制",
	"sn":     "序列号：字母、数字、下划线、短横线，3–64 位",
	"digits": "纯十进制数字：1–64 位",
	"ident":  "标识符：字母开头，字母 / 数字 / 下划线，2–64 位",
}

// rulePatterns 是规则名 → 正则。生成代码只做匹配，不在运行时解析规则名。
var rulePatterns = map[string]string{
	"mac":    `(?i)^([0-9a-f]{2}[:-]){5}[0-9a-f]{2}$|^[0-9a-f]{12}$`,
	"uuid":   `(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
	"sn":     `^[A-Za-z0-9_-]{3,64}$`,
	"digits": `^[0-9]{1,64}$`,
	"ident":  `^[A-Za-z][A-Za-z0-9_]{1,63}$`,
}

// ResolveBindRule 把契约里的 bind_method 归一化成规则名。
//
// 接受大小写与常见别名（mac_address → mac、serial → sn），拼错则报错并列出全部可选值。
func ResolveBindRule(name string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	// 去掉分隔符后再查别名：mac_address / MacAddress / mac-address 都归一成 macaddress。
	compact := strings.NewReplacer("_", "", "-", "", " ", "").Replace(n)
	if alias, ok := ruleAlias[compact]; ok {
		return alias, nil
	}
	if _, ok := BindRules[n]; ok {
		return n, nil
	}
	return "", fmt.Errorf("[ir:bind] bind_method = %q 不是已知的防呆规则 -> Hint: 可选值 %s",
		name, strings.Join(sortedRules(), " / "))
}

// ruleAlias 是规则别名 → 规范名。
var ruleAlias = map[string]string{
	"macaddress": "mac",
	"macaddr":    "mac",
	"serial":     "sn",
	"serialno":   "sn",
	"number":     "digits",
	"numeric":    "digits",
	"id":         "ident",
	"identifier": "ident",
}

// sortedRules 返回有序的规则名（用于错误提示）。
func sortedRules() []string {
	out := make([]string, 0, len(BindRules))
	for k := range BindRules {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BindRulePattern 返回规则对应的正则源码。
func BindRulePattern(rule string) string { return rulePatterns[rule] }

// BindRuleDescription 返回规则的人话说明。
func BindRuleDescription(rule string) string { return BindRules[rule] }

// ValidateBindRules 保证规则表与正则表一一对应（生成期调用，规则写错立即暴露）。
func ValidateBindRules() error {
	for name := range BindRules {
		if _, ok := rulePatterns[name]; !ok {
			return fmt.Errorf("[ir:bind] 规则 %q 缺少正则", name)
		}
	}
	for name := range rulePatterns {
		if _, ok := BindRules[name]; !ok {
			return fmt.Errorf("[ir:bind] 正则 %q 缺少说明", name)
		}
	}
	return nil
}
