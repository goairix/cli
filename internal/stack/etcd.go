package stack

import (
	"context"
	"errors"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"

	"github.com/goairix/cli/internal/locale"
)

func waitEtcdReady(ctx context.Context, endpoint string) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := pingEtcd(ctx, endpoint); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return locale.Errorf("local etcd at %s did not become ready: %v", "本地 etcd（%s）未能在超时时间内就绪：%v", endpoint, lastErr)
}

func pingEtcd(ctx context.Context, endpoint string) error {
	if !tcpReachable(endpoint) {
		return errors.New("etcd port unreachable")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 2 * time.Second,
		Logger:      zap.NewNop(),
	})
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	_, err = cli.Status(dialCtx, endpoint)
	return err
}

// syncEtcdConfig writes the synthesized local YAML directly to local etcd so local files remain the source of truth.
func syncEtcdConfig(ctx context.Context, endpoint, key string, data []byte) error {
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 3 * time.Second,
		Logger:      zap.NewNop(),
	})
	if err != nil {
		return fmt.Errorf("connect local etcd %s: %w", endpoint, err)
	}
	defer func() { _ = cli.Close() }()
	if _, err := cli.Put(opCtx, key, string(data)); err != nil {
		return fmt.Errorf("sync config to etcd key %s: %w", key, err)
	}
	return nil
}
