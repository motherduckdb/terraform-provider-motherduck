package sql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	duckdb "github.com/duckdb/duckdb-go/v2"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

type Config struct {
	Token           string
	Database        string
	AttachMode      string
	CustomUserAgent string
}

type Client struct {
	db      *sql.DB
	semOnce sync.Once
	sem     chan struct{}
	// statementTimeout overrides DefaultStatementTimeout when positive.
	statementTimeout time.Duration
}

// DefaultStatementTimeout bounds one SQL statement whose context carries no
// deadline. Terraform gives most operations no deadline, so without this bound
// a statement that MotherDuck never answers would hang the run until it is
// interrupted. Resources with a `timeouts` block set their own deadline, which
// takes precedence.
const DefaultStatementTimeout = 30 * time.Minute

type Row struct {
	row     *sql.Row
	err     error
	release func()
	wrap    func(error) error
	once    sync.Once
}

// statementContext returns the context for one admitted statement. A context
// that already has a deadline is returned unchanged. The time spent waiting
// for admission behind another statement is not counted.
func (c *Client) statementContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.statementLimit())
}

func (c *Client) statementLimit() time.Duration {
	if c.statementTimeout > 0 {
		return c.statementTimeout
	}
	return DefaultStatementTimeout
}

// statementError names the default statement deadline when it, and not the
// caller, ended the statement. DuckDB reports the interrupt without saying
// why the statement was stopped.
func (c *Client) statementError(parent, statement context.Context, err error) error {
	if err == nil || parent.Err() != nil || !errors.Is(statement.Err(), context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("MotherDuck SQL statement did not finish within %s and was canceled: %w", c.statementLimit(), err)
}

// RowScanner is the narrow result contract consumed by provider resources and
// data sources. Keeping callers on this interface lets hermetic contract tests
// supply deterministic rows without replacing the production database/sql
// implementation.
type RowScanner interface {
	Scan(dest ...any) error
}

// errNULQuery is returned instead of sending a statement that contains a NUL
// byte. The DuckDB C API truncates statements at the first NUL, so the parser
// would see a different statement than the caller built. The message omits the
// statement because the truncated text can contain part of a secret value.
var errNULQuery = errors.New("SQL statement contains a NUL byte and was not sent")

func checkQuery(query string) error {
	if strings.IndexByte(query, 0) >= 0 {
		return errNULQuery
	}
	return nil
}

// sqlSession is the subset of database/sql shared by *sql.DB and *sql.Conn.
type sqlSession interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type contextConnector struct {
	*duckdb.Connector
	initialize func(context.Context, driver.ExecerContext) error
}

// oneTimeInitializer bootstraps the shared DuckDB database exactly once. The
// MotherDuck token setting is database initialization state and cannot be set
// again on a pooled reconnect after an md: database has been attached. A
// failed initialization remains retryable with the next connection context.
//
// Session state such as the current database is per connection. The first
// connection records its default database after boot, and every later pooled
// connection selects it again so a replacement connection behaves the same.
type oneTimeInitializer struct {
	mu              sync.Mutex
	initialized     bool
	next            int
	queries         []string
	token           string
	defaultDatabase string
}

func (i *oneTimeInitializer) run(ctx context.Context, execer driver.ExecerContext) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	initCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if i.initialized {
		if i.defaultDatabase == "" {
			return nil
		}
		exec := func(query string) error {
			_, err := execer.ExecContext(initCtx, query, nil)
			return err
		}
		current := func() (string, error) {
			queryer, ok := execer.(driver.QueryerContext)
			if !ok {
				return "", errors.New("connection cannot run queries")
			}
			return currentDatabase(initCtx, queryer)
		}
		if err := useDatabase(i.defaultDatabase, exec, current); err != nil {
			if isMissingUseTarget(err) {
				// The default database was dropped after boot, for example by
				// destroying the motherduck_database that the provider
				// `database` argument names. Failing here would break every
				// later operation, so the connection keeps the DuckDB default
				// and later connections stop selecting the dropped database.
				tflog.Debug(initCtx, "default MotherDuck database no longer exists, keeping the connection default", map[string]any{"database": i.defaultDatabase})
				i.defaultDatabase = ""
				return nil
			}
			return fmt.Errorf("select default database on new connection: %s", redactToken(err.Error(), i.token))
		}
		return nil
	}
	for i.next < len(i.queries) {
		query := i.queries[i.next]
		if err := checkQuery(query); err != nil {
			return err
		}
		tflog.Debug(initCtx, "running MotherDuck SQL boot query", map[string]any{"query": redactToken(query, i.token)})
		if _, err := execer.ExecContext(initCtx, query, nil); err != nil {
			// A canceled ATTACH can complete remotely before reporting an
			// error. Retry the immutable attach statement idempotently so the
			// next connection does not need to guess whether it attached.
			if strings.HasPrefix(query, "ATTACH ") && strings.Contains(err.Error(), "Your MotherDuck databases are already attached") {
				retryQuery := strings.Replace(query, "ATTACH ", "ATTACH IF NOT EXISTS ", 1)
				if _, retryErr := execer.ExecContext(initCtx, retryQuery, nil); retryErr == nil {
					i.next++
					continue
				}
			}
			if isAuthenticationFailure(err) {
				return fmt.Errorf("MotherDuck rejected the SQL token. Check the provider `token` argument or the MOTHERDUCK_TOKEN environment variable, and confirm the token has not expired or been revoked. MotherDuck reported: %s", redactToken(err.Error(), i.token))
			}
			return fmt.Errorf("running boot query %q: %s%s", redactToken(query, i.token), redactToken(err.Error(), i.token), connectionFailureHint(err))
		}
		i.next++
	}
	if queryer, ok := execer.(driver.QueryerContext); ok {
		database, err := currentDatabase(initCtx, queryer)
		if err != nil {
			return fmt.Errorf("read default database after boot: %s", redactToken(err.Error(), i.token))
		}
		i.defaultDatabase = database
	}
	i.initialized = true
	return nil
}

// useDatabase selects a database. DuckDB resolves a one-part USE name to a
// schema of the current database before a database, so USE "sales" can stay in
// the current database when it has a schema named sales. The two-part form names
// the database, but it needs the main schema, which an Iceberg catalog can
// lack, so it runs only when the short form missed.
func useDatabase(database string, exec func(string) error, current func() (string, error)) error {
	name := sqlbuild.QuoteIdentifier(database)
	if err := exec("USE " + name); err != nil {
		return err
	}
	selected, err := current()
	if err != nil {
		return fmt.Errorf("read current database: %w", err)
	}
	if strings.EqualFold(selected, database) {
		return nil
	}
	return exec("USE " + name + ".main")
}

// isMissingUseTarget reports whether a USE statement failed because its
// database no longer exists. DuckDB reports this as a catalog error such as
// `SET schema: No catalog + schema named "analytics" found.`
func isMissingUseTarget(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "catalog error") && strings.Contains(msg, "no catalog + schema named")
}

// isAuthenticationFailure reports whether MotherDuck refused the SQL token
// while connecting, as opposed to a network failure or a later SQL error.
func isAuthenticationFailure(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "request is not authenticated") ||
		strings.Contains(msg, "check your motherduck token") ||
		isRefusedTokenExchange(msg)
}

// isRefusedTokenExchange reports whether MotherDuck refused to exchange the
// token for a session token. A revoked or expired access token fails this way,
// and the MotherDuck client reports it as "Could not connect to MotherDuck"
// with the gRPC status PERMISSION_DENIED.
func isRefusedTokenExchange(lowerMsg string) bool {
	return strings.Contains(lowerMsg, "rpc 'create_slt'") &&
		(strings.Contains(lowerMsg, "(permission_denied,") || strings.Contains(lowerMsg, "(unauthenticated,"))
}

// A version rejection can be wrapped in a generic connection failure.
// Check the specific cause before suggesting network troubleshooting.
func connectionFailureHint(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "your motherduck extension is too new"):
		return " Use the production MotherDuck extension supported by the target region. Check for an extension override or retry after the rollout completes."
	case strings.Contains(msg, "your motherduck extension is old and no longer supported"):
		return " Start a new Terraform process and refresh any preinstalled extension for the provider's embedded DuckDB version."
	case strings.Contains(msg, "your motherduck extension is running on duckdb") &&
		(strings.Contains(msg, "which is no longer supported") || strings.Contains(msg, "which is not yet supported")):
		return " Choose a provider release that embeds a supported DuckDB version. Changing the standalone DuckDB CLI does not change the provider."
	case !strings.Contains(msg, "could not connect to motherduck"):
		return ""
	}
	return ". Terraform could not reach MotherDuck from this machine. This is a network, proxy, DNS, or TLS problem rather than a token problem, so replacing the token does not help. When the error includes a gRPC msg, it names the step that failed, such as DNS resolution or TLS certificate verification"
}

func currentDatabase(ctx context.Context, queryer driver.QueryerContext) (string, error) {
	rows, err := queryer.QueryContext(ctx, "SELECT current_database()", nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	values := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(values); err != nil {
		return "", err
	}
	if len(values) != 1 {
		return "", fmt.Errorf("expected one column, got %d", len(values))
	}
	database, ok := values[0].(string)
	if !ok {
		return "", fmt.Errorf("unexpected current_database() value %T", values[0])
	}
	return database, nil
}

// Connect supplies each pool connection's current operation context to the
// MotherDuck boot queries instead of retaining the first operation's context.
func (c *contextConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		initErr := errors.New("DuckDB connection does not support context-aware initialization")
		if closeErr := conn.Close(); closeErr != nil {
			return nil, errors.Join(initErr, closeErr)
		}
		return nil, initErr
	}
	if err := c.initialize(ctx, execer); err != nil {
		if closeErr := conn.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	return conn, nil
}

// Scan releases the client for the next operation. Releasing is guarded so a
// second Scan on the same Row cannot release another operation's admission.
func (r *Row) Scan(dest ...any) error {
	if r.release != nil {
		defer r.once.Do(r.release)
	}
	if r.err != nil {
		return r.err
	}
	err := r.row.Scan(dest...)
	if r.wrap != nil {
		err = r.wrap(err)
	}
	return err
}

func New(ctx context.Context, cfg Config) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return &Client{}, nil
	}

	dsn := ":memory:"
	if cfg.CustomUserAgent != "" {
		dsn += "?custom_user_agent=" + url.QueryEscape(cfg.CustomUserAgent)
	}

	duckdbConnector, err := duckdb.NewConnector(dsn, nil)
	if err != nil {
		return nil, err
	}
	initialize := &oneTimeInitializer{queries: bootQueries(token, cfg), token: token}
	connector := &contextConnector{Connector: duckdbConnector, initialize: initialize.run}

	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return &Client{db: db}, nil
}

// bootQueries returns the one-time MotherDuck initialization statements for a
// trimmed token and the configured attach target.
func bootQueries(token string, cfg Config) []string {
	queries := []string{
		"INSTALL motherduck",
		"LOAD motherduck",
		"SET motherduck_token = " + sqlbuild.StringLiteral(token),
	}
	database := strings.TrimSpace(cfg.Database)
	attachMode := strings.TrimSpace(cfg.AttachMode)
	if attachMode == "" {
		// MotherDuck can send an account default for an unset mode. Set the
		// mode the attach below implies, so that a default never hides
		// databases from a refresh or saves an attachment to the workspace.
		attachMode = "workspace"
		if database != "" {
			attachMode = "single"
		}
	}
	queries = append(queries, "SET motherduck_attach_mode = "+sqlbuild.StringLiteral(attachMode))
	// Without a database, initialize the workspace explicitly. Otherwise the
	// first md_user() query can be answered by local DuckDB as "duckdb" even
	// though the MotherDuck token is configured.
	queries = append(queries, "ATTACH "+sqlbuild.StringLiteral("md:"+database))
	return queries
}

func (c *Client) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}

func (c *Client) Available() bool {
	return c != nil && c.db != nil
}

// acquire admits one SQL operation at a time on the shared connection.
// Waiting observes ctx, so an operation whose timeout expires or that is
// canceled while queued behind another statement returns promptly.
func (c *Client) acquire(ctx context.Context) error {
	c.semOnce.Do(func() { c.sem = make(chan struct{}, 1) })
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) release() {
	<-c.sem
}

func (c *Client) Exec(ctx context.Context, query string, args ...any) error {
	if !c.Available() {
		return ErrMissingToken
	}
	if err := checkQuery(query); err != nil {
		return err
	}
	if err := c.acquire(ctx); err != nil {
		return err
	}
	defer c.release()
	statementCtx, cancel := c.statementContext(ctx)
	defer cancel()
	return c.statementError(ctx, statementCtx, execOn(statementCtx, c.db, query, args...))
}

func execOn(ctx context.Context, session sqlSession, query string, args ...any) error {
	if err := checkQuery(query); err != nil {
		return err
	}
	_, err := session.ExecContext(ctx, query, args...)
	return err
}

func (c *Client) AttachDatabase(ctx context.Context, database string) error {
	if strings.TrimSpace(database) == "" {
		return nil
	}
	return c.Exec(ctx, "ATTACH IF NOT EXISTS "+sqlbuild.StringLiteral("md:"+database))
}

func (c *Client) WithDatabaseUse(ctx context.Context, database string, fn func(exec func(string, ...any) error) error) error {
	if !c.Available() {
		return ErrMissingToken
	}
	if strings.TrimSpace(database) == "" {
		return fn(func(query string, args ...any) error {
			return c.Exec(ctx, query, args...)
		})
	}
	if err := c.acquire(ctx); err != nil {
		return err
	}
	defer c.release()
	parent := ctx
	ctx, cancelStatement := c.statementContext(ctx)
	defer cancelStatement()

	// A dedicated connection lets the scope discard it when the previous
	// database cannot be restored, so later operations never inherit the
	// temporary USE target from the pooled connection.
	conn, err := c.db.Conn(ctx)
	if err != nil {
		return err
	}
	discard := false
	defer func() {
		if discard {
			// Returning driver.ErrBadConn from Raw makes database/sql close
			// the connection instead of returning it to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}()

	use := func(ctx context.Context, database string) error {
		return useDatabase(database,
			func(query string) error { return execOn(ctx, conn, query) },
			func() (string, error) { return scalarStringOn(ctx, conn, "SELECT current_database()") })
	}
	previous, err := scalarStringOn(ctx, conn, "SELECT current_database()")
	if err != nil {
		return fmt.Errorf("read current database: %w", err)
	}
	if err := use(ctx, database); err != nil {
		discard = true
		return c.statementError(parent, ctx, err)
	}
	// Discard the connection unless the previous database is restored, which
	// also covers a panic inside fn.
	discard = true
	runErr := fn(func(query string, args ...any) error {
		return execOn(ctx, conn, query, args...)
	})
	// Restoration must survive cancellation of the operation that changed USE.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	restoreErr := use(restoreCtx, previous)
	if restoreErr != nil {
		return errors.Join(runErr, fmt.Errorf("restore previous database %q: %w", previous, restoreErr))
	}
	discard = false
	return c.statementError(parent, ctx, runErr)
}

// QueryRow holds the client's single admission slot until Scan is called on
// the returned row, so callers must always call Scan. Inside a WithDatabaseUse
// callback, use the exec function it provides instead of calling the client.
func (c *Client) QueryRow(ctx context.Context, query string, args ...any) RowScanner {
	if !c.Available() {
		return &Row{err: ErrMissingToken}
	}
	if err := checkQuery(query); err != nil {
		return &Row{err: err}
	}
	if err := c.acquire(ctx); err != nil {
		return &Row{err: err}
	}
	statementCtx, cancel := c.statementContext(ctx)
	return &Row{
		row: c.db.QueryRowContext(statementCtx, query, args...),
		// The statement context must outlive Scan, which reads the row.
		release: func() {
			cancel()
			c.release()
		},
		wrap: func(err error) error { return c.statementError(ctx, statementCtx, err) },
	}
}

func (c *Client) QueryRowsJSON(ctx context.Context, query string, args ...any) (result string, err error) {
	if !c.Available() {
		return "", ErrMissingToken
	}
	if err := checkQuery(query); err != nil {
		return "", err
	}
	if err := c.acquire(ctx); err != nil {
		return "", err
	}
	defer c.release()
	statementCtx, cancel := c.statementContext(ctx)
	defer cancel()
	defer func() { err = c.statementError(ctx, statementCtx, err) }()
	rows, err := c.db.QueryContext(statementCtx, query, args...)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()

	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	columnTypes, err := rows.ColumnTypes()
	if err != nil {
		return "", err
	}
	out := make([]map[string]any, 0)
	values := make([]any, len(cols))
	targets := make([]any, len(cols))
	valueTypes := make([]*columnType, len(cols))
	for i := range cols {
		// Column names are case folded. When two columns fold to the same
		// name, the later column wins, matching earlier provider releases.
		cols[i] = strings.ToLower(cols[i])
		targets[i] = &values[i]
		valueTypes[i] = parseColumnType(columnTypes[i].DatabaseTypeName())
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return "", err
		}
		row := make(map[string]any, len(cols))
		for i, col := range cols {
			row[col] = normalizeTyped(values[i], valueTypes[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (c *Client) ScalarString(ctx context.Context, query string, args ...any) (string, error) {
	if !c.Available() {
		return "", ErrMissingToken
	}
	if err := checkQuery(query); err != nil {
		return "", err
	}
	if err := c.acquire(ctx); err != nil {
		return "", err
	}
	defer c.release()
	statementCtx, cancel := c.statementContext(ctx)
	defer cancel()
	value, err := scalarStringOn(statementCtx, c.db, query, args...)
	return value, c.statementError(ctx, statementCtx, err)
}

func scalarStringOn(ctx context.Context, session sqlSession, query string, args ...any) (string, error) {
	var value sql.NullString
	if err := session.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
		return "", err
	}
	return value.String, nil
}

func (c *Client) Exists(ctx context.Context, query string, args ...any) (bool, error) {
	if !c.Available() {
		return false, ErrMissingToken
	}
	if err := checkQuery(query); err != nil {
		return false, err
	}
	if err := c.acquire(ctx); err != nil {
		return false, err
	}
	defer c.release()
	statementCtx, cancel := c.statementContext(ctx)
	defer cancel()
	var count int
	if err := c.db.QueryRowContext(statementCtx, query, args...).Scan(&count); err != nil {
		return false, c.statementError(ctx, statementCtx, err)
	}
	return count > 0, nil
}

// normalizeValue converts one scanned DuckDB value into a JSON-friendly value
// using the column's DuckDB type name.
func normalizeValue(value any, databaseTypeName string) any {
	return normalizeTyped(value, parseColumnType(databaseTypeName))
}

// normalizeTyped converts scanned DuckDB values into JSON-friendly values,
// recursing through lists, structs, maps, and unions. The column type tells
// UUID bytes apart from BLOB bytes at any nesting depth.
func normalizeTyped(value any, t *columnType) any {
	switch v := value.(type) {
	case nil:
		return nil
	case []byte:
		if t.is("UUID") && len(v) == 16 {
			return formatUUIDBytes(v)
		}
		return hex.EncodeToString(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	case duckdb.UUID:
		return formatUUIDBytes(v[:])
	case *duckdb.UUID:
		if v == nil {
			return nil
		}
		return formatUUIDBytes(v[:])
	case duckdb.Decimal:
		if v.Value == nil {
			return nil
		}
		// json.Number keeps the exact decimal text instead of rounding
		// through float64.
		return json.Number(v.String())
	case duckdb.Interval:
		return formatInterval(v)
	case duckdb.Union:
		return duckdb.Union{Tag: v.Tag, Value: normalizeTyped(v.Value, t.field(v.Tag))}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeTyped(item, t.element())
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = normalizeTyped(item, t.field(key))
		}
		return out
	case duckdb.OrderedMap:
		var out duckdb.OrderedMap
		keys, values := v.Keys(), v.Values()
		for i := range keys {
			out.Set(comparableKey(normalizeTyped(keys[i], t.mapKey())), normalizeTyped(values[i], t.mapValue()))
		}
		return out
	case duckdb.Map:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[fmt.Sprint(normalizeTyped(key, t.mapKey()))] = normalizeTyped(item, t.mapValue())
		}
		return out
	default:
		if _, err := json.Marshal(v); err == nil {
			return v
		}
		return fmt.Sprint(v)
	}
}

// comparableKey keeps normalized map keys usable as OrderedMap keys, which
// are compared with ==.
func comparableKey(key any) any {
	if key == nil || reflect.TypeOf(key).Comparable() {
		return key
	}
	return fmt.Sprint(key)
}

// formatInterval renders an interval the way DuckDB casts INTERVAL to
// VARCHAR, for example "7 days" or "1 year 2 months 03:04:05.5".
func formatInterval(v duckdb.Interval) string {
	var parts []string
	unit := func(n int64, name string) string {
		if n == 1 || n == -1 {
			return fmt.Sprintf("%d %s", n, name)
		}
		return fmt.Sprintf("%d %ss", n, name)
	}
	if v.Months != 0 {
		years := v.Months / 12
		months := v.Months - years*12
		if years != 0 {
			parts = append(parts, unit(int64(years), "year"))
		}
		if months != 0 {
			parts = append(parts, unit(int64(months), "month"))
		}
	}
	if v.Days != 0 {
		parts = append(parts, unit(int64(v.Days), "day"))
	}
	if v.Micros != 0 {
		sign := ""
		micros := uint64(v.Micros) // #nosec G115 -- only used when v.Micros is positive.
		if v.Micros < 0 {
			sign = "-"
			// Negating in int64 wraps for the minimum value, and the
			// unsigned conversion of that result is still the exact magnitude.
			micros = uint64(-v.Micros) // #nosec G115 -- see the comment above.
		}
		const microsPerSecond = uint64(time.Second / time.Microsecond)
		hours := micros / (3600 * microsPerSecond)
		micros -= hours * 3600 * microsPerSecond
		minutes := micros / (60 * microsPerSecond)
		micros -= minutes * 60 * microsPerSecond
		seconds := micros / microsPerSecond
		micros -= seconds * microsPerSecond
		clock := fmt.Sprintf("%s%02d:%02d:%02d", sign, hours, minutes, seconds)
		if micros != 0 {
			clock += "." + strings.TrimRight(fmt.Sprintf("%06d", micros), "0")
		}
		parts = append(parts, clock)
	}
	if len(parts) == 0 {
		return "00:00:00"
	}
	return strings.Join(parts, " ")
}

func formatUUIDBytes(v []byte) string {
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16])
}

func redactToken(query, token string) string {
	if token == "" {
		return query
	}
	redacted := strings.ReplaceAll(query, sqlbuild.StringLiteral(token), "'<redacted>'")
	escapedToken := strings.ReplaceAll(token, "'", "''")
	redacted = strings.ReplaceAll(redacted, escapedToken, "<redacted>")
	return strings.ReplaceAll(redacted, token, "<redacted>")
}
