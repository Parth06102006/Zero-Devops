package migrations

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

func TestPostgresDeploymentOutboxMigrationRoundTrip(t *testing.T) {
	dsn := os.Getenv("WORKER_DATABASE_DSN")
	if dsn == "" {
		t.Skip("set WORKER_DATABASE_DSN to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	exec := func(statement string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) (string, string) {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, down, ok := strings.Cut(string(data), "-- +goose Down")
		if !ok {
			t.Fatalf("%s has no Down section", name)
		}
		return up, down
	}

	// Use a private schema so applying and rolling back the migration cannot touch existing tables.
	schema := "migration_test_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	exec("CREATE SCHEMA " + schema)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := conn.ExecContext(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("remove test schema: %v", err)
		}
	}()
	exec("SET search_path TO " + schema)
	base, _ := read("20260701203442_create_worker_deployments_table.sql")
	up, down := read("20261202195000_add_deployment_outbox.sql")
	exec(base)
	exec(up)
	exec("INSERT INTO deployments (id, clone_url, status) VALUES ('00000000-0000-0000-0000-000000000001', 'fixture', 'deploying')")
	exec(down)
	var restored string
	if err := conn.QueryRowContext(ctx, "SELECT status FROM deployments WHERE id = '00000000-0000-0000-0000-000000000001'").Scan(&restored); err != nil {
		t.Fatal(err)
	}
	if restored != "building" {
		t.Fatalf("rolled back deployment status = %q, want building", restored)
	}
	exec("INSERT INTO deployments (id, clone_url) VALUES ('00000000-0000-0000-0000-000000000002', 'fixture')")
	var status string
	if err := conn.QueryRowContext(ctx, "SELECT status FROM deployments WHERE id = '00000000-0000-0000-0000-000000000002'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("restored deployment default = %q, want pending", status)
	}
	exec(up)
}
