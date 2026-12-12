package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
	"flacdownloader/internal/ui"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "", i18n.T("path to the configuration file", "配置文件路径"))
	showVersion := flag.Bool("version", false, i18n.T("print version and exit", "输出版本并退出"))
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*configPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	paths, err := config.Locate(configPath)
	if err != nil {
		return err
	}
	cfg, err := paths.LoadConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := site.NewWithDownloadLimits(nil, time.Duration(cfg.RequestIntervalMS)*time.Millisecond,
		cfg.SiteDownloadConcurrency, cfg.SourceDownloadConcurrency)
	_, err = tea.NewProgram(ui.New(ctx, client, cfg, paths), tea.WithContext(ctx)).Run()
	return err
}
