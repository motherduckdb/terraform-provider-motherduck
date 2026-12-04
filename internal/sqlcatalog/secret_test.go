package sqlcatalog

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/sqlbuild"
)

// openSecrets returns an in-memory DuckDB with a temporary secret for each
// name. TYPE http is a built-in DuckDB secret type, so tests stay offline
// without extension autoloading.
func openSecrets(t *testing.T, names ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, name := range names {
		statement := strings.Replace("CREATE SECRET <name> (TYPE http)", "<name>", sqlbuild.QuoteIdentifier(name), 1)
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

// Temporary secrets live in memory storage, not in MotherDuck.
func inMemoryStorage(query string) string {
	return strings.ReplaceAll(query, "storage = 'motherduck'", "storage = 'memory'")
}

func TestFoldSecretNameLowersOnlyASCIILetters(t *testing.T) {
	for name, want := range map[string]string{
		"MySecret": "mysecret",
		"MYSECRET": "mysecret",
		"Äpfel":    "Äpfel",
		"ÄPFEL":    "Äpfel",
		"äpfel":    "äpfel",
	} {
		if got := FoldSecretName(name); got != want {
			t.Errorf("FoldSecretName(%q) = %q, want %q", name, got, want)
		}
	}
}

// DuckDB 2.0 keeps the spelling of CREATE SECRET "MySecret", and DuckDB 1.5
// stored it as "mysecret". The lookup must find the secret that DDL on the
// configured name addresses in both cases, even when lower() also matches a
// secret whose name differs in the case of a non-ASCII letter.
func TestSecretByNameResolvesLikeDuckDB(t *testing.T) {
	for _, stored := range []string{"MySecret", "mysecret"} {
		db := openSecrets(t, stored, "äpfel", "Äpfel")
		for configured, want := range map[string]string{
			"MySecret": stored,
			"MYSECRET": stored,
			"mysecret": stored,
			"Äpfel":    "Äpfel",
			"ÄPFEL":    "Äpfel",
			"äpfel":    "äpfel",
		} {
			query, args := SecretByName("name", configured)
			var got string
			if err := db.QueryRow(inMemoryStorage(query), args...).Scan(&got); err != nil {
				t.Fatalf("lookup %q with %q stored: %v", configured, stored, err)
			}
			if got != want {
				t.Errorf("lookup %q with %q stored found secret %q, want %q", configured, stored, got, want)
			}
		}
	}
}

// DuckDB resolves names by the same rule the lookup uses, so the secret it
// finds is the one DROP SECRET removes.
func TestSecretByNameMatchesDropSecret(t *testing.T) {
	for _, configured := range []string{"MYSECRET", "ÄPFEL", "äpfel"} {
		db := openSecrets(t, "MySecret", "äpfel", "Äpfel")
		query, args := SecretByName("name", configured)
		var found string
		if err := db.QueryRow(inMemoryStorage(query), args...).Scan(&found); err != nil {
			t.Fatalf("lookup %q: %v", configured, err)
		}
		if _, err := db.Exec(strings.Replace("DROP SECRET <name>", "<name>", sqlbuild.QuoteIdentifier(configured), 1)); err != nil {
			t.Fatalf("drop %q: %v", configured, err)
		}
		var remaining int
		if err := db.QueryRow("SELECT count(*) FROM duckdb_secrets() WHERE name = ?", found).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 0 {
			t.Errorf("lookup %q found %q, but DROP SECRET removed a different secret", configured, found)
		}
	}
}

// The secrets listing filter keeps only the secret a name resolves to. lower()
// alone would also return "äpfel" for "Äpfel", which DuckDB keeps apart. A
// name with no folded match still lists the secrets lower() matches, as
// SecretByName finds them.
func TestSecretNameFilterListsOnlyTheResolvedSecret(t *testing.T) {
	for _, stored := range []string{"MySecret", "mysecret"} {
		db := openSecrets(t, stored, "äpfel", "Äpfel", "öl")
		for configured, want := range map[string]string{
			"MySecret": stored,
			"MYSECRET": stored,
			"Äpfel":    "Äpfel",
			"ÄPFEL":    "Äpfel",
			"äpfel":    "äpfel",
			"ÖL":       "öl",
			"missing":  "",
		} {
			filter := inMemoryStorage(SecretNameFilter(configured))
			rows, err := db.Query(strings.Replace("SELECT name FROM duckdb_secrets() WHERE storage = 'memory' AND <filter> ORDER BY name", "<filter>", filter, 1))
			if err != nil {
				t.Fatalf("list %q: %v", configured, err)
			}
			var names []string
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					t.Fatal(err)
				}
				names = append(names, name)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			_ = rows.Close()
			if got := strings.Join(names, ","); got != want {
				t.Errorf("list %q with %q stored returned %q, want %q", configured, stored, got, want)
			}
		}
	}
}
