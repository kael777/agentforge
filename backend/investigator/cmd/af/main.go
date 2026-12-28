// af 在本机读取演示清单和历史。命令入口不初始化模型或远程客户端。
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/cli"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	app := cli.App{Reader: source.Fixture{}}
	if cache, err := os.UserCacheDir(); err == nil {
		app.History = audit.NewJSONL(filepath.Join(cache, "agentforge", "af", "demo-v1"))
	}
	code := app.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
