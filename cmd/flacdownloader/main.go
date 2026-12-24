package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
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
	opts, err := parseCLI(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if opts.showVersion {
		fmt.Println(version)
		return
	}
	if err := run(opts); err != nil {
		os.Exit(reportRunError(os.Stderr, opts.url != "", err))
	}
}

func reportRunError(stderr io.Writer, directMode bool, err error) int {
	if directMode && errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintln(stderr, i18n.T("Download canceled", "下载已取消"))
		return 130
	}
	_, _ = fmt.Fprintln(stderr, err)
	return 1
}

func run(opts cliOptions) error {
	netenv.Init()
	paths, err := config.Locate(opts.configPath)
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.configPath) == "" {
		if _, err := config.EnsureDefault(paths.Config); err != nil {
			return err
		}
	}
	cfg, err := paths.LoadConfig()
	if err != nil {
		return err
	}
	client := site.NewWithDownloadLimit(nil, time.Duration(cfg.RequestIntervalMS)*time.Millisecond, cfg.DownloadConcurrency)
	if opts.url != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runDirectDownload(ctx, client, cfg, paths, opts, os.Stdout)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	model := ui.New(ctx, client, cfg, paths)
	model.SetDebug(opts.debug)
	_, err = tea.NewProgram(model, tea.WithContext(ctx)).Run()
	return err
}
