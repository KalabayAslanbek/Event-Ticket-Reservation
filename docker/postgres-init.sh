#!/bin/sh
# Runs once, when the database volume is empty (docker-entrypoint-initdb.d).
# Creates the test database and applies every file in /migrations to both
# the main database and the test database, so the schema has one source.
set -eu

psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -c "CREATE DATABASE tickets_test"

for database in "$POSTGRES_DB" tickets_test; do
	for file in /migrations/*.sql; do
		echo "applying $file to $database"
		psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$database" -f "$file"
	done
done
