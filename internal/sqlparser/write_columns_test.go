package sqlparser

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

func writeColumnCatalog(t *testing.T, dialect, sql string) *catalog.Catalog {
	t.Helper()
	parser, err := NewParser(dialect)
	require.NoError(t, err)
	cat, err := parser.ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	return cat
}

func TestWriteColumnsMySQLAutoIncrement(t *testing.T) {
	cat := writeColumnCatalog(t, "mysql", `
CREATE TABLE bills(id int AUTO_INCREMENT PRIMARY KEY, old_id int);
ALTER TABLE bills RENAME COLUMN id TO bill_id;
CREATE TABLE next_bills(id int PRIMARY KEY);
ALTER TABLE next_bills MODIFY id bigint AUTO_INCREMENT;
CREATE TABLE plain(id int PRIMARY KEY AUTO_INCREMENT);
ALTER TABLE plain CHANGE id bill_id int;`)
	require.True(t, cat.FindTable("bills").Columns[0].AutoIncrement)
	require.False(t, cat.FindTable("bills").Columns[1].AutoIncrement)
	require.True(t, cat.FindTable("next_bills").Columns[0].AutoIncrement)
	require.False(t, cat.FindTable("plain").Columns[0].AutoIncrement)
}

func TestWriteColumnsSerialDefaultChange(t *testing.T) {
	cat := writeColumnCatalog(t, "postgresql", `
CREATE TABLE bills(id serial, counter bigserial, ordinal smallserial);
ALTER TABLE bills ALTER COLUMN id DROP DEFAULT;
ALTER TABLE bills ALTER COLUMN counter SET DEFAULT 42;
ALTER TABLE bills ALTER COLUMN ordinal DROP DEFAULT, ALTER COLUMN ordinal ADD GENERATED ALWAYS AS IDENTITY;`)
	cols := cat.FindTable("bills").Columns
	for _, col := range cols {
		require.Empty(t, col.SerialType)
	}
	require.Equal(t, "int", cols[0].FullType)
	require.Empty(t, cols[0].Default)
	require.Equal(t, "bigint", cols[1].FullType)
	require.Equal(t, "42", cols[1].Default)
	require.Equal(t, "smallint", cols[2].FullType)
	require.True(t, cols[2].Identity.Always)
}

func TestWriteColumnsGenerated(t *testing.T) {
	for _, tc := range []struct{ engine, ddl string }{
		{"postgresql", `
CREATE TABLE bills(cost int, gross int GENERATED ALWAYS AS (cost * 2) STORED);
ALTER TABLE bills ADD COLUMN vat int GENERATED ALWAYS AS (cost / 10) VIRTUAL;
ALTER TABLE bills RENAME COLUMN cost TO net;`},
		{"sqlite", `
CREATE TABLE bills(cost INTEGER, gross INTEGER GENERATED ALWAYS AS (cost * 2) STORED);
ALTER TABLE bills ADD COLUMN vat INTEGER AS (cost / 10);
ALTER TABLE bills RENAME COLUMN cost TO net;`},
		{"mysql", `
CREATE TABLE bills(net int, gross int GENERATED ALWAYS AS (net * 2) STORED, vat int);
ALTER TABLE bills MODIFY vat int AS (net / 10) VIRTUAL;`},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			cols := writeColumnCatalog(t, tc.engine, tc.ddl).FindTable("bills").Columns
			require.Len(t, cols, 3)
			require.Nil(t, cols[0].Generated)
			if tc.engine == "sqlite" {
				require.Equal(t, "INTEGER", cols[1].FullType)
			}
			for i, col := range cols[1:] {
				require.NotNil(t, col.Generated)
				require.Equal(t, i == 0, col.Generated.Stored)
				require.Contains(t, col.Generated.Expression, "net")
				require.NotContains(t, col.Generated.Expression, "cost")
				require.Empty(t, col.Default)
			}
		})
	}
}

func TestWriteColumnsPostgresAlter(t *testing.T) {
	cat := writeColumnCatalog(t, "postgresql", `
CREATE TYPE public.serial AS ENUM ('low', 'high');
CREATE TABLE docs(id serial, kind public.serial, plain integer DEFAULT 1, a int GENERATED ALWAYS AS (plain * 2) STORED, b int GENERATED ALWAYS AS (plain * 3) STORED);
ALTER TABLE docs ADD COLUMN n bigserial;
ALTER TABLE docs ALTER COLUMN id TYPE bigint;
ALTER TABLE docs ALTER COLUMN a SET EXPRESSION AS (plain + 1);
ALTER TABLE docs ALTER COLUMN b DROP EXPRESSION;
ALTER TABLE docs RENAME COLUMN plain TO score;`)
	cols := cat.FindTable("docs").Columns
	require.NotEmpty(t, cols[0].SerialType)
	require.Empty(t, cols[1].SerialType)
	require.Empty(t, cols[2].SerialType)
	require.Equal(t, "1", cols[2].Default)
	require.NotNil(t, cols[3].Generated)
	require.True(t, cols[3].Generated.Stored)
	require.Contains(t, cols[3].Generated.Expression, "score")
	require.Contains(t, cols[3].Generated.Expression, "+")
	require.Nil(t, cols[4].Generated)
	require.NotEmpty(t, cols[5].SerialType)
}

func TestWriteColumnsSQLiteRowID(t *testing.T) {
	for _, tc := range []struct {
		ddl             string
		alias, nullable bool
	}{
		{"(id INTEGER PRIMARY KEY)", true, false},
		{"(id INTEGER PRIMARY KEY AUTOINCREMENT)", true, false},
		{"(id INTEGER PRIMARY KEY DESC)", false, true},
		{"(id INTEGER PRIMARY KEY DESC NOT NULL)", false, false},
		{"(id INTEGER, PRIMARY KEY (id DESC))", true, false},
		{`(id "INTEGER", PRIMARY KEY (("ID")))`, true, false},
		{"(id INT EGER PRIMARY KEY)", false, true},
		{"(id INTEGER(8) PRIMARY KEY)", false, true},
		{"(id INTEGER PRIMARY KEY) WITHOUT ROWID", false, false},
		{"(id TEXT PRIMARY KEY) STRICT", false, false},
		{"(id INTEGER PRIMARY KEY) STRICT", true, false},
		{"(id TEXT PRIMARY KEY)", false, true},
		{"(id INTEGER, other INTEGER NOT NULL, PRIMARY KEY(id,other))", false, true},
		{"(id TEXT, other INT, PRIMARY KEY(id,other)) WITHOUT ROWID, STRICT", false, false},
		{"(id INT NOT NULL, other TEXT, PRIMARY KEY(id,other))", false, false},
	} {
		t.Run(tc.ddl, func(t *testing.T) {
			cat := writeColumnCatalog(t, "sqlite", "CREATE TABLE docs"+tc.ddl+"; ALTER TABLE docs RENAME COLUMN id TO doc_id;")
			col := cat.FindTable("docs").Columns[0]
			require.Equal(t, tc.alias, col.RowIDAlias)
			require.Equal(t, tc.nullable, col.IsNullable())
			require.True(t, col.NotNull, "retain legacy model mapping for primary keys")
		})
	}
}

func TestWriteColumnsDefaults(t *testing.T) {
	cat := writeColumnCatalog(t, "sqlite", `
CREATE TABLE docs(id INTEGER PRIMARY KEY, created TEXT DEFAULT (datetime('now', 'localtime')));
ALTER TABLE docs ADD COLUMN amount INT DEFAULT (1 + 3);`)
	cols := cat.FindTable("docs").Columns
	require.Equal(t, "(datetime('now', 'localtime'))", cols[1].Default)
	require.Equal(t, "(1 + 3)", cols[2].Default)
}

func TestWriteColumnsPostgresDropCascade(t *testing.T) {
	cat := writeColumnCatalog(t, "postgresql", `
CREATE TABLE bills (
	cost int,
	gross int GENERATED ALWAYS AS (cost * 2) STORED PRIMARY KEY,
	fixed int GENERATED ALWAYS AS (4) STORED
);
ALTER TABLE bills DROP COLUMN cost CASCADE;
ALTER TABLE bills ADD COLUMN gross int;`)
	bills := cat.FindTable("bills")
	require.Len(t, bills.Columns, 2)
	require.Nil(t, bills.PrimaryKey)
	require.Equal(t, "fixed", bills.Columns[0].Name)
	require.NotNil(t, bills.Columns[0].Generated)
	require.Equal(t, "gross", bills.Columns[1].Name)
	require.Nil(t, bills.Columns[1].Generated)
}

func TestWriteColumnsMySQLChange(t *testing.T) {
	cat := writeColumnCatalog(t, "mysql", `
CREATE TABLE bills(cost int, total int AS (cost + 10) STORED);
ALTER TABLE bills CHANGE total gross INT;
ALTER TABLE bills ADD COLUMN vat int GENERATED ALWAYS AS (cost / 10) STORED;
ALTER TABLE bills ADD COLUMN ref int AUTO_INCREMENT UNIQUE;`)
	cols := cat.FindTable("bills").Columns
	require.Nil(t, cols[1].Generated)
	require.NotNil(t, cols[2].Generated)
	require.True(t, cols[2].Generated.Stored)
	require.True(t, cols[3].AutoIncrement)
	require.False(t, cols[3].IsNullable())
}

func TestWriteColumnsDDL(t *testing.T) {
	for _, tc := range []struct{ dialect, ddl string }{
		{"postgresql", `
CREATE TABLE bills (id serial PRIMARY KEY, cost integer NOT NULL,
 gross integer GENERATED ALWAYS AS (cost * 2) STORED,
 tax integer GENERATED ALWAYS AS (cost / 10) VIRTUAL);
ALTER TABLE bills RENAME COLUMN cost TO net;
CREATE TABLE readings (value serial);
ALTER TABLE readings ALTER COLUMN value TYPE bigint, ALTER COLUMN value DROP NOT NULL;`},
		{"sqlite", `
CREATE TABLE bills (id INTEGER PRIMARY KEY DESC, cost INTEGER NOT NULL,
 gross INTEGER GENERATED ALWAYS AS (cost * 2) STORED,
 tax INTEGER AS (cost / 10));
ALTER TABLE bills RENAME COLUMN cost TO net;
CREATE TABLE logs (id INTEGER PRIMARY KEY) WITHOUT ROWID, STRICT;
CREATE TABLE split (id INT EGER PRIMARY KEY);`},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			cat := writeColumnCatalog(t, tc.dialect, tc.ddl)
			gen, err := ddlgen.New(tc.dialect)
			require.NoError(t, err)
			out, err := gen.Generate(cat)
			require.NoError(t, err)
			require.Contains(t, out, "GENERATED ALWAYS AS")
			require.Contains(t, out, "STORED")
			again := writeColumnCatalog(t, tc.dialect, out)
			for _, table := range cat.Schemas[0].Tables {
				current := again.FindTable(table.Name)
				require.NotNil(t, current)
				require.Equal(t, table.WithoutRowID, current.WithoutRowID)
				require.Equal(t, table.Strict, current.Strict)
				for i, col := range table.Columns {
					got := current.Columns[i]
					require.Equal(t, col.IsNullable(), got.IsNullable(), out)
					require.Equal(t, col.RowIDAlias, got.RowIDAlias, out)
					require.Equal(t, col.SerialType, got.SerialType, out)
					require.Equal(t, col.Generated, got.Generated, out)
				}
			}
			reserialized, err := gen.Generate(again)
			require.NoError(t, err)
			require.Equal(t, out, reserialized)
		})
	}
}

func TestSQLiteWriteColumnDefaults(t *testing.T) {
	for _, tc := range []struct {
		column, typ, value string
		notNull            bool
	}{
		{"x TEXT DEFAULT new", "TEXT", "new", false},
		{"x TEXT NOT NULL DEFAULT no", "TEXT", "no", true},
		{"x TEXT DEFAULT current", "TEXT", "current", false},
		{"x TEXT DEFAULT key", "TEXT", "key", false},
		{"x TEXT DEFAULT action", "TEXT", "action", false},
		{`x TEXT DEFAULT "none"`, "TEXT", `"none"`, false},
		{"x TEXT NOT NULL DEFAULT pending", "TEXT", "pending", true},
		{`x TEXT DEFAULT "some thing" NOT NULL`, "TEXT", `"some thing"`, true},
		{"x DEFAULT fresh", "any", "fresh", false},
		{"x NOT NULL DEFAULT pending", "any", "pending", true},
		{"x DEFAULT 9", "any", "9", false},
		{`x "DEFAULT" DEFAULT active`, `"DEFAULT"`, "active", false},
		{"x TEXT DEFAULT /* note */ fresh", "TEXT", "fresh", false},
		{"x TEXT DEFAULT 'new'", "TEXT", "'new'", false},
		{"x TEXT DEFAULT CURRENT_TIMESTAMP", "TEXT", "CURRENT_TIMESTAMP", false},
		{"x TEXT DEFAULT 'CURRENT_TIMESTAMP'", "TEXT", "'CURRENT_TIMESTAMP'", false},
	} {
		t.Run(tc.column, func(t *testing.T) {
			for _, ddl := range []string{"CREATE TABLE bills(cost INTEGER, " + tc.column + ");", "CREATE TABLE bills(cost INTEGER); ALTER TABLE bills ADD COLUMN " + tc.column + ";"} {
				cat := writeColumnCatalog(t, "sqlite", ddl)
				col := cat.FindTable("bills").Columns[1]
				require.Equal(t, tc.typ, col.Type, ddl)
				require.Equal(t, tc.value, col.Default, ddl)
				require.Equal(t, tc.notNull, col.NotNull, ddl)
			}
		})
	}
}

func TestSQLiteUntypedComputedDDL(t *testing.T) {
	const source = `CREATE TABLE bills(id INTEGER PRIMARY KEY,cost INTEGER,code AS (printf('%03d',cost)) STORED, tagged ANY AS (printf('%03d',cost)));
ALTER TABLE bills ADD COLUMN formatted AS (printf('%04d',cost));`
	cat := writeColumnCatalog(t, "sqlite", source)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	out, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, out, `"code" GENERATED ALWAYS AS`)
	require.Contains(t, out, `"formatted" GENERATED ALWAYS AS`)
	require.Contains(t, out, `"tagged" ANY GENERATED ALWAYS AS`)
	again := writeColumnCatalog(t, "sqlite", out)
	reserialized, err := gen.Generate(again)
	require.NoError(t, err)
	require.Equal(t, out, reserialized)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	for _, ddl := range []string{source, out} {
		cmd := exec.CommandContext(t.Context(), sqlite, "-batch", "-bail", "-init", os.DevNull, ":memory:")
		cmd.Stdin = strings.NewReader(ddl + `
INSERT INTO bills(cost) VALUES(7);
SELECT typeof(code), code, typeof(formatted), formatted, typeof(tagged), tagged FROM bills;`)
		result, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", result)
		require.Equal(t, "text|007|text|0007|integer|7\n", string(result))
	}
}

func TestWriteColumnsSerialGeneratedDDL(t *testing.T) {
	gen, err := ddlgen.New("postgresql")
	require.NoError(t, err)
	for _, tc := range []struct{ name, initial, final string }{
		{"serial", "serial", "bigint"},
		{"numeric", "serial", "numeric"},
		{"identity", "integer GENERATED ALWAYS AS IDENTITY", "bigint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "CREATE TABLE bills(id " + tc.initial + " PRIMARY KEY, cost int, legacy serial);" +
				"ALTER TABLE bills ALTER COLUMN id TYPE " + tc.final + ", ALTER COLUMN legacy TYPE bigint;" +
				"ALTER TABLE bills ADD multiplier " + tc.final + " GENERATED ALWAYS AS (id*cost) STORED;" +
				"ALTER TABLE bills ADD CONSTRAINT multiplier_check CHECK (multiplier > 0);"
			cat := writeColumnCatalog(t, "postgresql", source)
			out, err := gen.Generate(cat)
			require.NoError(t, err)
			require.Contains(t, out, `ALTER COLUMN "id" TYPE`)
			require.Contains(t, out, `ALTER COLUMN "legacy" TYPE`)
			require.Contains(t, out, `ADD COLUMN "multiplier"`)
			require.Less(t, strings.Index(out, `ALTER COLUMN "id" TYPE`), strings.Index(out, `ADD COLUMN "multiplier"`))
			require.Less(t, strings.Index(out, `ADD COLUMN "multiplier"`), strings.Index(out, `"multiplier_check"`))
			if tc.initial == "serial" {
				require.Contains(t, out, `"id" serial`)
			}
			again, err := gen.Generate(writeColumnCatalog(t, "postgresql", out))
			require.NoError(t, err)
			require.Equal(t, out, again)
			t.Run("restore", func(t *testing.T) {
				replayIdentity(t, out, "INSERT INTO bills(cost) VALUES(9) RETURNING id, cost, multiplier, pg_typeof(id);", "1|9|9|"+tc.final+"\n")
			})
		})
	}
	t.Run("self reference", func(t *testing.T) {
		const source = `CREATE TABLE bills(id serial PRIMARY KEY, cost int, parent bigint);
ALTER TABLE bills ALTER COLUMN id TYPE bigint;
ALTER TABLE bills ADD multiplier bigint GENERATED ALWAYS AS (id*cost) STORED UNIQUE;
ALTER TABLE bills ADD FOREIGN KEY(parent) REFERENCES bills(multiplier);`
		out, err := gen.Generate(writeColumnCatalog(t, "postgresql", source))
		require.NoError(t, err)
		require.Contains(t, out, `ADD UNIQUE ("multiplier")`)
		require.Contains(t, out, `ADD FOREIGN KEY ("parent") REFERENCES "bills" ("multiplier")`)
		require.Less(t, strings.Index(out, `ADD UNIQUE ("multiplier")`), strings.Index(out, `ADD FOREIGN KEY`))
		require.Equal(t, 1, strings.Count(out, "REFERENCES"))
		again, err := gen.Generate(writeColumnCatalog(t, "postgresql", out))
		require.NoError(t, err)
		require.Equal(t, out, again)
		t.Run("restore", func(t *testing.T) {
			replayIdentity(t, out, "INSERT INTO bills(cost) VALUES(9); INSERT INTO bills(cost,parent) VALUES(3,9) RETURNING parent,multiplier;", "9|6\n")
		})
	})
	t.Run("cannot preserve order", func(t *testing.T) {
		source := "CREATE TABLE bills(id serial PRIMARY KEY); ALTER TABLE bills ALTER COLUMN id TYPE numeric; ALTER TABLE bills ADD multiplier numeric GENERATED ALWAYS AS (id*2) STORED; ALTER TABLE bills ADD cost integer;"
		cat := writeColumnCatalog(t, "postgresql", source)
		_, err := gen.Generate(cat)
		require.ErrorContains(t, err, "multiplier")
		require.ErrorContains(t, err, "bills")
	})
}

func TestSQLiteKeywordDefaults(t *testing.T) {
	const source = `CREATE TABLE parents(id INTEGER PRIMARY KEY);
CREATE TABLE bills(id INTEGER PRIMARY KEY, enabled TEXT NOT NULL DEFAULT no, status TEXT DEFAULT current, alias TEXT DEFAULT key,
 parent_id INTEGER REFERENCES parents(id) ON DELETE SET DEFAULT ON UPDATE CASCADE);
ALTER TABLE bills ADD flag TEXT DEFAULT no;
INSERT INTO bills DEFAULT VALUES;`
	cat := writeColumnCatalog(t, "sqlite", source)
	table := cat.FindTable("bills")
	require.Len(t, table.ForeignKeys, 1)
	require.Equal(t, "SET DEFAULT", table.ForeignKeys[0].OnDelete)
	require.Equal(t, "CASCADE", table.ForeignKeys[0].OnUpdate)
	gen, err := ddlgen.New("sqlite")
	require.NoError(t, err)
	out, err := gen.Generate(cat)
	require.NoError(t, err)
	require.Contains(t, out, `"enabled" TEXT NOT NULL DEFAULT no`)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 CLI not installed")
	}
	for _, ddl := range []string{source, out + "INSERT INTO bills DEFAULT VALUES;"} {
		cmd := exec.CommandContext(t.Context(), sqlite, ":memory:")
		cmd.Stdin = strings.NewReader(ddl + "SELECT enabled,status,alias,flag FROM bills;")
		result, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", result)
		require.Equal(t, "no|current|key|no\n", string(result))
	}
}
