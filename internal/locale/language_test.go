package locale

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestLocalizedErrorsKeepContext(t *testing.T) {
	if err := Chinese.Localize(context.Canceled); err.Error() != "操作已取消" || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cause := errors.New("ENOENT")
	inner := Errorf("missing: %w", "文件缺失：%w", cause)
	wrapped := Errorf("config: %w", "配置：%w", inner)
	if got := Chinese.Localize(wrapped); got.Error() != "配置：文件缺失：ENOENT" || !errors.Is(got, cause) {
		t.Fatal(got)
	}
	for _, err := range []error{fmt.Errorf("rollback: %w", inner), errors.Join(inner, errors.New("rollback"))} {
		if got := Chinese.Localize(err); !strings.Contains(got.Error(), "rollback") || !errors.Is(got, cause) {
			t.Fatal(got)
		}
	}
}
