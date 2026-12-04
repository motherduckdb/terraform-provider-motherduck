package sqlcatalog

import (
	"strings"

	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

// DuckDB resolves a secret name by comparing it with only the ASCII letters A
// to Z folded, so `MySecret` and `MYSECRET` name the same secret, while
// `Äpfel` and `äpfel` are two different secrets. The stored spelling depends on
// the DuckDB version that created the secret. DuckDB 1.5 lowered the ASCII
// letters, so `MySecret` was stored as `mysecret`. DuckDB 2.0 keeps the
// spelling of the CREATE SECRET statement. Lookups compare the folded key, so
// they find a secret whichever version created it.

// secretNameKey is the SQL expression for the folded key of the secret name in
// the given column. lower() would also fold non-ASCII letters, which DuckDB
// keeps apart.
func secretNameKey(column string) string {
	return "translate(" + column + ", 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz')"
}

// SecretByName returns a query and its arguments that select the given
// columns of the MotherDuck secret a configured name resolves to.
//
// The filter fetches every secret that lower() matches, and the ordering
// prefers the secret whose folded key equals the folded configured name,
// which is the secret DDL on that name addresses. A name that only lower()
// matches is still found.
func SecretByName(columns, name string) (string, []any) {
	query := "SELECT " + columns + " FROM duckdb_secrets() WHERE lower(name) = lower(?) AND storage = 'motherduck' ORDER BY " + secretNameKey("name") + " = ? DESC, name LIMIT 1"
	return query, []any{name, FoldSecretName(name)}
}

// SecretNameFilter returns a condition on duckdb_secrets() rows that keeps the
// MotherDuck secrets a configured name resolves to, by the same rule as
// SecretByName. When a secret has the folded key of the name, only that
// secret matches. Otherwise every secret that lower() matches is kept.
func SecretNameFilter(name string) string {
	key := sqlbuild.StringLiteral(FoldSecretName(name))
	return "lower(name) = lower(" + sqlbuild.StringLiteral(name) + ") AND (" + secretNameKey("name") + " = " + key +
		" OR NOT EXISTS (SELECT 1 FROM duckdb_secrets() AS stored WHERE stored.storage = 'motherduck' AND " + secretNameKey("stored.name") + " = " + key + "))"
}

// FoldSecretName returns the key DuckDB compares secret names by, the name
// with only the ASCII letters A to Z lowered.
func FoldSecretName(name string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, name)
}
