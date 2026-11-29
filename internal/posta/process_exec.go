package posta

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"time"
)

type ExecResult struct {
	OK     bool
	Code   int
	Stdout string
	Stderr string
}

// Exec — внешняя программа: массив аргументов без оболочки, stdin закрыт, по таймауту — завершение. onLine — строки stdout по мере вывода.
func Exec(ctx context.Context, name string, args []string, timeout time.Duration, env []string, onLine func(string)) ExecResult {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	var scanErr error
	cmd.Stderr = &stderr
	if onLine != nil {
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return ExecResult{Code: -1, Stderr: err.Error()}
		}
		if err := cmd.Start(); err != nil {
			return ExecResult{Code: -1, Stderr: "Не удалось запустить программу."}
		}
		sc := bufio.NewScanner(io.TeeReader(pipe, &stdout))
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			onLine(sc.Text())
		}
		if scanErr = sc.Err(); scanErr != nil {
			// Stop the child before Wait: a failed scanner no longer drains
			// stdout, so the child could otherwise block on a full pipe.
			cancel()
		}
	} else {
		cmd.Stdout = &stdout
		if err := cmd.Start(); err != nil {
			return ExecResult{Code: -1, Stderr: "Не удалось запустить программу."}
		}
	}
	err := cmd.Wait()
	r := ExecResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		r.Code, r.Stderr = -1, "Превышено время ожидания."
		return r
	}
	if scanErr != nil {
		r.Code, r.Stderr = -1, "Ошибка чтения вывода программы: "+scanErr.Error()
		return r
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			r.Code = ee.ExitCode()
		} else {
			r.Code = -1
		}
		return r
	}
	r.OK = true
	return r
}
