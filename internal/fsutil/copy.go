package fsutil

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/hitto/hitsc/internal/execx"
)

func CopyRootFS(src, dst string) error {
	if src == "" || dst == "" {
		return fmt.Errorf("source and destination are required")
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("rootfs template is not readable: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("rootfs template is not a regular file: %s", src)
	}
	if dstInfo, err := os.Stat(dst); err == nil {
		if !dstInfo.Mode().IsRegular() {
			return fmt.Errorf("rootfs destination exists but is not a regular file: %s", dst)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	if runtime.GOOS == "linux" {
		if _, err := execx.Run(30*time.Minute, "cp", "--reflink=auto", src, dst); err == nil {
			return nil
		}
		if _, err := execx.Run(30*time.Minute, "cp", src, dst); err == nil {
			return nil
		}
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode())
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
