package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanProto(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rejects service without grpc-server", func(t *testing.T) {
		p, err := NewProject(pack, "orders", "example.com/shop/orders", []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for _, name := range []string{"go.mod", ".goairix.yaml"} {
			if err := os.WriteFile(filepath.Join(dir, name), files[name].Data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := PlanProto(t.Context(), dir, "invoice"); err == nil {
			t.Fatal("expected error when grpc-server is not enabled")
		}
	})

	t.Run("generates buf-compliant proto contract", func(t *testing.T) {
		p, err := NewProject(pack, "orders", "example.com/shop/orders", []string{"grpc-server"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for _, name := range []string{"go.mod", ".goairix.yaml"} {
			if err := os.WriteFile(filepath.Join(dir, name), files[name].Data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := PlanProto(t.Context(), dir, "invoice")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(plan.Path, "api/proto/invoice/v1/") || !strings.HasSuffix(plan.Path, "_invoice.proto") {
			t.Fatalf("unexpected proto path: %s", plan.Path)
		}
		src := string(plan.Changes.files[plan.Path].After.Data)
		for _, want := range []string{
			`syntax = "proto3";`,
			`package example_com.shop.orders.invoice.v1;`,
			`option go_package = "example.com/shop/orders/api/generated/go/proto/invoice/v1;invoicev1";`,
			`service InvoiceService`,
			`rpc GetInvoice(GetInvoiceRequest) returns (GetInvoiceResponse);`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("proto missing %q:\n%s", want, src)
			}
		}
		if err := ApplyProto(t.Context(), dir, plan); err != nil {
			t.Fatalf("ApplyProto failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, plan.Path)); err != nil {
			t.Fatalf("expected written proto file %s: %v", plan.Path, err)
		}
	})
}
