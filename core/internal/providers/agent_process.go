package providers

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
)

const maxAgentOutput = 16 << 20

func runAgentProcess(ctx context.Context, executable string, args []string, cwd string, env []string, input io.Reader, consume func([]byte) error) error {
	return runAgentProcessExit(ctx, executable, args, cwd, env, input, consume, 0)
}

func runAgentProcessExit(ctx context.Context, executable string, args []string, cwd string, env []string, input io.Reader, consume func([]byte) error, expectedExit int) error {
	return agentProcess(ctx, executable, args, cwd, env, input, consume, expectedExit, false, false)
}

func agentProcess(ctx context.Context, executable string, args []string, cwd string, env []string, input io.Reader, consume func([]byte) error, expectedExit int, help, keepInput bool, stderr ...io.Writer) error {
	if ctx.Err() != nil {
		return ctxError(ctx)
	}
	cmd := exec.Command(executable, args...)
	cmd.Dir, cmd.Env = cwd, env
	prepareAgentProcess(cmd)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return fail("llm.connection", "")
	}
	defer output.Close()
	if help {
		cmd.Stderr = cmd.Stdout
	} else if len(stderr) > 0 {
		cmd.Stderr = stderr[0]
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fail("llm.connection", "")
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		return fail("llm.connection", "")
	}
	cleanup, err := containAgentProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fail("llm.connection", "")
	}
	defer cleanup()
	stop := context.AfterFunc(ctx, func() {
		cleanup()
		_ = output.Close()
		_ = stdin.Close()
	})
	defer stop()
	go func() {
		if input != nil {
			_, _ = io.Copy(stdin, input)
		}
		if !keepInput {
			_ = stdin.Close()
		}
	}()
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 64<<10), maxAgentOutput)
	total := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		total += len(line) + 1
		if total > maxAgentOutput {
			err = fail("llm.parse", "")
			break
		}
		if err = consume(line); err != nil {
			break
		}
	}
	if err == nil && scanner.Err() != nil {
		err = fail("llm.parse", "")
	}
	if err != nil {
		cleanup()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctxError(ctx)
	}
	if err != nil {
		return err
	}
	if waitErr == nil && expectedExit == 0 {
		return nil
	}
	var exited *exec.ExitError
	if errors.As(waitErr, &exited) && exited.ExitCode() == expectedExit {
		return nil
	}
	return fail("llm.connection", "")
}

func (p Provider) agentCapture(ctx context.Context, args []string, cwd string, env []string, help bool, expectedExit int) (string, error) {
	var result strings.Builder
	err := agentProcess(ctx, p.executable, args, cwd, env, nil, func(line []byte) error {
		if result.Len()+len(line)+1 > 1<<20 {
			return fail("llm.parse", "")
		}
		result.Write(line)
		result.WriteByte('\n')
		return nil
	}, expectedExit, help, false)
	return result.String(), err
}
