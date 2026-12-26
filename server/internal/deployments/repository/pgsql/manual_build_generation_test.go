package pgsql

import (
	"Zero_Devops/server/internal/deployments/contract"
	"Zero_Devops/server/internal/domain"
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
)

type generationDBState struct {
	projectUpdate string
	outboxPayload []byte
	committed     bool
}

type generationConnector struct{ state *generationDBState }
type generationDriver struct{ state *generationDBState }
type generationConn struct{ state *generationDBState }
type generationTx struct{ state *generationDBState }
type generationRows struct {
	columns []string
	values  [][]driver.Value
	index   int
}

func (c generationConnector) Connect(context.Context) (driver.Conn, error) {
	return &generationConn{state: c.state}, nil
}
func (c generationConnector) Driver() driver.Driver { return generationDriver(c) }
func (d generationDriver) Open(string) (driver.Conn, error) {
	return &generationConn{state: d.state}, nil
}
func (c *generationConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *generationConn) Close() error                        { return nil }
func (c *generationConn) Begin() (driver.Tx, error)           { return &generationTx{state: c.state}, nil }
func (c *generationConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c.Begin()
}
func (c *generationConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "UPDATE projects") {
		c.state.projectUpdate = query
		if strings.Contains(query, "desired_revision_generation = desired_revision_generation + 1") {
			return generationRow([]string{"desired_revision_generation", "next_build_number"}, int64(1), int64(1)), nil
		}
		return generationRow([]string{"next_build_number"}, int64(1)), nil
	}
	if strings.Contains(query, "INSERT INTO deployments") {
		return generationRow([]string{"id"}, "dep-01"), nil
	}
	return nil, driver.ErrSkip
}
func (c *generationConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.Contains(query, "INSERT INTO deployment_outbox") || len(args) < 4 {
		return nil, driver.ErrSkip
	}
	payload, ok := args[3].Value.([]byte)
	if !ok {
		return nil, driver.ErrSkip
	}
	c.state.outboxPayload = append([]byte(nil), payload...)
	return driver.RowsAffected(1), nil
}
func (tx *generationTx) Commit() error {
	tx.state.committed = true
	return nil
}
func (*generationTx) Rollback() error { return nil }
func generationRow(columns []string, values ...driver.Value) driver.Rows {
	return &generationRows{columns: columns, values: [][]driver.Value{values}}
}
func (r *generationRows) Columns() []string { return r.columns }
func (*generationRows) Close() error        { return nil }
func (r *generationRows) Next(dest []driver.Value) error {
	if r.index >= len(r.values) {
		return io.EOF
	}
	copy(dest, r.values[r.index])
	r.index++
	return nil
}

func TestStoreManualBuildWithOutboxAdvancesZeroGeneration(t *testing.T) {
	state := &generationDBState{}
	db := sql.OpenDB(generationConnector{state: state})
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	repo := NewPgSQLDeploymentRepository(db)
	deployment := &domain.Deployment{
		UserID: "user-01", RepoID: 34, CloneURL: "https://github.com/acme/web.git",
		Status: domain.DeploymentStatusPending, ProjectID: "proj-abc", GithubInstallationID: "installation-01",
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", RequestedRef: "refs/heads/main", Trigger: "manual",
		ConfigurationSnapshot: domain.BuildConfiguration{
			Executable: "npm", Args: []string{"run", "build"}, WorkingDir: ".", ScannerPolicyVersion: "v1",
		}, ConfigurationVersion: 1, CommandPolicyVersion: "v1", ManualIdempotencyKey: "idem-01",
	}
	got, err := repo.StoreProjectBuildWithOutbox(context.Background(), domain.StoreProjectBuildWithOutboxParams{
		Deployment: deployment, EventID: "event-01", InstallationID: 12, CorrelationID: "request-01",
	})
	if err != nil {
		t.Fatalf("StoreProjectBuildWithOutbox() error = %v", err)
	}
	if !strings.Contains(state.projectUpdate, "desired_revision_generation = desired_revision_generation + 1") {
		t.Fatal("manual build transaction did not advance project generation")
	}
	if !state.committed || got.DesiredRevisionGeneration != 1 {
		t.Fatalf("manual build was not committed with generation 1: committed=%v deployment=%+v", state.committed, got)
	}
	request, err := contract.DecodeV3(state.outboxPayload)
	if err != nil {
		t.Fatalf("decode stored deploy.jobs V3: %v", err)
	}
	if request.Generation != 1 {
		t.Fatalf("outbox generation = %d, want 1", request.Generation)
	}
}
