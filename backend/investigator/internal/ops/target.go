package ops

import (
	"errors"
	"strings"
)

type Target struct {
	Environment string
	App         string
}

// ParseTarget 解析 environment/app 格式的目标，不检查应用是否存在或已授权。
func ParseTarget(raw string) (Target, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != 2 {
		return Target{}, errors.New("invalid target: expected environment/app")
	}

	environment, app := parts[0], parts[1]
	if environment == "" || app == "" {
		return Target{}, errors.New("environment and app must not be empty")
	}
	if !ValidResourceName(environment) || !ValidResourceName(app) {
		return Target{}, errors.New("invalid target: names must start with a lowercase letter and contain only a-z, 0-9 or hyphens")
	}

	return Target{
		Environment: environment,
		App:         app,
	}, nil
}
