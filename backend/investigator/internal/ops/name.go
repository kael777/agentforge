package ops

import "regexp"

var resourceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// ValidResourceName 检查单个资源名称的格式，不查询资源是否存在。
func ValidResourceName(name string) bool {
	return resourceNamePattern.MatchString(name)
}
