package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/netenv"
	"flacdownloader/internal/site"
	"flacdownloader/internal/ui"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "", i18n.T("path to the configuration file", "配置文件路径"))
	showVersion := flag.Bool("version", false, i18n.T("print version and exit", "输出版本并退出"))
	var debug bool
	debugUsage := i18n.T("enable debug mode (show fd_sp status and quota)", "启用调试模式（顶部显示 fd_sp 状态与剩余额度）")
	flag.BoolVar(&debug, "d", false, debugUsage)
	flag.BoolVar(&debug, "debug", false, debugUsage)
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*configPath, debug); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(configPath string, debug bool) error {
	netenv.Init()
	paths, err := config.Locate(configPath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(configPath) == "" {
		if _, err := config.EnsureDefault(paths.Config); err != nil {
			return err
		}
	}
	cfg, err := paths.LoadConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := site.NewWithDownloadLimits(nil, time.Duration(cfg.RequestIntervalMS)*time.Millisecond,
		cfg.SiteDownloadConcurrency, cfg.SourceDownloadConcurrency)
	model := ui.New(ctx, client, cfg, paths)
	model.SetDebug(debug)
	_, err = tea.NewProgram(model, tea.WithContext(ctx)).Run()
	return err
}
