// Build the server with -tags sqlite_fts5: the search index is an FTS5 virtual
// table and github.com/mattn/go-sqlite3 only compiles FTS5 when that tag is set.
module github.com/reisinger-pictures/ideas/backend

go 1.24

require (
	github.com/coreos/go-oidc/v3 v3.12.0
	github.com/go-pdf/fpdf v0.9.0
	github.com/mattn/go-sqlite3 v1.14.24
	golang.org/x/crypto v0.31.0
	golang.org/x/image v0.23.0
	golang.org/x/net v0.33.0
	golang.org/x/oauth2 v0.24.0
)

require github.com/go-jose/go-jose/v4 v4.0.2 // indirect
