package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"flacdownloader/internal/i18n"
)

var errSkip = i18n.Error("skipped existing file", "已跳过同名文件")
var errReconfirm = i18n.Error("target file changed; confirmation required again", "目标文件已变更，需重新确认")
var publishMu sync.Mutex

func confirm(ctx context.Context, observer observer, root *os.Root, output, target string) (os.FileInfo, error) {
	info, err := root.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, i18n.Error("target path is occupied by a directory, symlink, or special file", "目标位置已被目录、链接或特殊文件占用")
	}
	yes, err := observer.Overwrite(ctx, filepath.Join(output, target))
	if err != nil {
		return nil, err
	}
	if !yes {
		return nil, errSkip
	}
	return info, nil
}

func publish(ctx context.Context, observer observer, root *os.Root, output, stage, target string, prior os.FileInfo) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := publishChecked(ctx, root, stage, target, prior)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if errors.Is(err, errReconfirm) {
			prior, err = confirm(ctx, observer, root, output, target)
			if err != nil {
				return err
			}
			continue
		}
		return err
	}
	return i18n.Error("target file kept changing during publish; please download again", "提交时目标文件持续变化，请重新下载")
}

func publishChecked(ctx context.Context, root *os.Root, stage, target string, prior os.FileInfo) error {
	// Keep the final check and commit together for workers in this process.
	publishMu.Lock()
	defer publishMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := root.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return publishNew(root, stage, target)
	}
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() {
		return i18n.Error("target path changed unexpectedly", "目标位置发生变化")
	}
	if prior == nil || !os.SameFile(prior, current) || prior.Size() != current.Size() ||
		!prior.ModTime().Equal(current.ModTime()) {
		return errReconfirm
	}
	return root.Rename(stage, target)
}

func skipped(output, target string, err error) (Result, error) {
	if errors.Is(err, errSkip) {
		return Result{Path: filepath.Join(output, target), Skipped: true}, nil
	}
	return Result{}, err
}
