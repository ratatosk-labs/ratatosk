package store

import "database/sql"

// NullID is id as a nullable column, NULL for 0.
func NullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

// NullStr is s as a nullable column, NULL for "".
func NullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
