package sqlparser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	pg "github.com/sqlc-dev/oliphant"
	"github.com/stretchr/testify/require"
	"github.com/tkcrm/pgxgen/internal/ddlgen"
	"github.com/tkcrm/pgxgen/internal/sqlparser/catalog"
)

const postgresNamespaces = `
CREATE TYPE fixture_mood AS ENUM ('yes', 'no');
CREATE TABLE fixture_mood_history (state fixture_mood DEFAULT 'yes'::fixture_mood CHECK (state <> 'no'::fixture_mood));
CREATE SCHEMA fixture_shop;
CREATE SCHEMA "fixture_odd.""zone";
CREATE TYPE "fixture_odd.""zone"."State.Type" AS ENUM ('new', 'done');
CREATE TABLE public.fixture_users (id integer PRIMARY KEY, shop_id integer, states "fixture_odd.""zone"."State.Type"[]);
CREATE TABLE fixture_shop.fixture_users (id integer PRIMARY KEY, owner_id integer REFERENCES public.fixture_users(id));
CREATE TABLE fixture_shop.fixture_orders (
    user_id integer REFERENCES fixture_shop.fixture_users(id),
    state "fixture_odd.""zone"."State.Type",
    manager integer REFERENCES fixture_users(id)
);
ALTER TABLE public.fixture_users ADD CONSTRAINT fixture_shop_fk FOREIGN KEY (shop_id) REFERENCES fixture_shop.fixture_users(id) ON DELETE CASCADE;
CREATE INDEX fixture_lookup ON public.fixture_users(shop_id);
CREATE INDEX fixture_lookup ON fixture_shop.fixture_users(owner_id);
COMMENT ON TABLE fixture_shop.fixture_users IS 'shop users';
COMMENT ON COLUMN fixture_shop.fixture_users.owner_id IS 'owner';
CREATE VIEW "fixture_odd.""zone".fixture_roster AS SELECT u.id FROM fixture_shop.fixture_users u;
COMMENT ON VIEW "fixture_odd.""zone".fixture_roster IS 'shop roster';
CREATE VIEW fixture_shop.fixture_moods AS SELECT 'yes'::fixture_mood AS current_state FROM fixture_mood_history;
CREATE VIEW public.fixture_roster AS SELECT * FROM "fixture_odd.""zone".fixture_roster;
`

func pgSchemaDDL(t *testing.T, sql string) string {
	t.Helper()
	cat, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql)})
	require.NoError(t, err)
	gen, err := ddlgen.New("postgresql")
	require.NoError(t, err)
	ddl, err := gen.Generate(cat)
	require.NoError(t, err)
	return ddl
}

func TestPostgresSchemaQualifiers(t *testing.T) {
	ddl := pgSchemaDDL(t, postgresNamespaces)
	for _, fragment := range []string{
		`CREATE TABLE "public"."fixture_users"`,
		`CREATE TABLE "fixture_shop"."fixture_users"`,
		`REFERENCES "fixture_shop"."fixture_users" ("id") ON DELETE CASCADE`,
		`REFERENCES "public"."fixture_users" ("id")`,
		`CREATE TYPE "fixture_odd.""zone"."State.Type" AS ENUM`,
		`"states" "fixture_odd.""zone"."State.Type"[]`,
		`CREATE INDEX "fixture_lookup" ON "fixture_shop"."fixture_users"`,
		`COMMENT ON TABLE "fixture_shop"."fixture_users" IS 'shop users'`,
		`COMMENT ON COLUMN "fixture_shop"."fixture_users"."owner_id" IS 'owner'`,
		`COMMENT ON VIEW "fixture_odd.""zone"."fixture_roster" IS 'shop roster'`,
		`CREATE VIEW "public"."fixture_roster"`,
	} {
		require.Contains(t, ddl, fragment)
	}
	require.NotContains(t, ddl, "[][]")
	require.Less(t, strings.Index(ddl, "CREATE TYPE"), strings.Index(ddl, "CREATE TABLE"))
	require.Less(t, strings.Index(ddl, `CREATE VIEW "fixture_odd.""zone"`), strings.Index(ddl, `CREATE VIEW "public"`))
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresDropQualifiedIndex(t *testing.T) {
	ddl := pgSchemaDDL(t, postgresNamespaces+"DROP INDEX fixture_shop.fixture_lookup;")
	require.Equal(t, 1, strings.Count(ddl, `CREATE INDEX "fixture_lookup"`))
	require.Contains(t, ddl, `CREATE INDEX "fixture_lookup" ON "public"."fixture_users"`)
}

// Snapshot catalog identities and targets, without comparing allocation-specific OIDs.
const postgresNamespaceSnapshot = `
SET LOCAL search_path = pg_catalog;
WITH objects AS (
    SELECT n.nspname, c.relname, c.relkind, c.oid
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE left(c.relname, length('fixture_')) = 'fixture_'
), entries AS (
    SELECT jsonb_build_array(nspname, relname, relkind, obj_description(oid,'pg_class'),
        CASE relkind WHEN 'v' THEN pg_get_viewdef(oid) WHEN 'i' THEN pg_get_indexdef(oid) END) AS entry
    FROM objects
    UNION ALL
    SELECT jsonb_build_array(nspname, relname, a.attnum, a.attname, format_type(a.atttypid,a.atttypmod),
        a.attnotnull, col_description(o.oid,a.attnum),pg_get_expr(d.adbin,d.adrelid))
    FROM objects o JOIN pg_attribute a ON o.oid=a.attrelid
    LEFT JOIN pg_attrdef d ON (d.adrelid,d.adnum)=(o.oid,a.attnum) WHERE a.attnum>0
    UNION ALL
    SELECT jsonb_build_array(nspname, relname, k.conname, pg_get_constraintdef(k.oid))
    FROM objects o JOIN pg_constraint k ON o.oid=k.conrelid
    UNION ALL
    SELECT jsonb_build_array(n.nspname, t.typname, e.enumlabel, e.enumsortorder)
    FROM pg_enum e JOIN pg_type t ON e.enumtypid=t.oid JOIN pg_namespace n ON n.oid=t.typnamespace
    WHERE left(n.nspname, length('fixture_'))='fixture_'
)
SELECT jsonb_agg(entry ORDER BY entry) FROM entries;
`

func TestPostgresSchemaRestore(t *testing.T) {
	dsn := os.Getenv("PGXGEN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set PGXGEN_TEST_POSTGRES_DSN for a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Both runs create uniquely named objects. A collision aborts before any
	// changes to existing objects, and no DROP command is needed to compare them.
	prefix := fmt.Sprintf("pgxgen%d_", time.Now().UnixNano())
	fixture := func(s string) string { return strings.ReplaceAll(s, "fixture_", prefix) }
	source := fixture(postgresNamespaces)
	snapshot := fixture(postgresNamespaceSnapshot)
	ddl := pgSchemaDDL(t, source)
	cmd := exec.CommandContext(ctx, "psql", "-X", "-w", "-qAt", "-v", "ON_ERROR_STOP=1", "-d", dsn)
	cmd.Stdin = strings.NewReader("BEGIN; SET LOCAL search_path=public; SAVEPOINT original;\n" + source + snapshot +
		"ROLLBACK TO original; SET LOCAL search_path=pg_catalog;\n" + ddl + snapshot + "ROLLBACK;")
	out, err := cmd.Output()
	if failure, ok := errors.AsType[*exec.ExitError](err); ok {
		t.Fatalf("psql: %s", strings.ReplaceAll(string(failure.Stderr), dsn, "<dsn>"))
	}
	require.NoError(t, err)
	rows := strings.Split(strings.TrimSpace(string(out)), "\n")
	require.Len(t, rows, 2)
	require.NotEmpty(t, rows[0])
	require.JSONEq(t, rows[0], rows[1])
}

func TestPostgresViewDependencyScopes(t *testing.T) {
	const sql = `
CREATE TABLE users (id int PRIMARY KEY);
CREATE VIEW old AS SELECT id FROM users;
CREATE SCHEMA shop;
CREATE VIEW shop.roster AS WITH users AS (SELECT id FROM users) SELECT * FROM users;
CREATE VIEW newest AS SELECT id FROM old;
CREATE OR REPLACE VIEW old AS SELECT id FROM shop.roster;
`
	ddl := pgSchemaDDL(t, sql)
	require.Contains(t, ddl, `WITH users AS (SELECT id FROM public.users) SELECT * FROM users`)
	require.Contains(t, ddl, `SELECT id FROM public.old`)
	require.Less(t, strings.Index(ddl, `CREATE VIEW "shop"."roster"`), strings.Index(ddl, `CREATE VIEW "public"."old"`))
	require.Less(t, strings.Index(ddl, `CREATE VIEW "public"."old"`), strings.Index(ddl, `CREATE VIEW "public"."newest"`))
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresSharedEnumNames(t *testing.T) {
	const sql = `
CREATE TYPE state AS ENUM ('first');
CREATE SCHEMA shop;
CREATE TYPE shop.state AS ENUM ('second');
CREATE TABLE shop.items (status state, history state[], local_status shop.state);
`
	ddl := pgSchemaDDL(t, sql)
	require.Contains(t, ddl, `"status" public.state`)
	require.Contains(t, ddl, `"history" public.state[]`)
	require.Contains(t, ddl, `"local_status" shop.state`)
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresEnumCatalogTypes(t *testing.T) {
	const sql = `
CREATE SCHEMA shop;
CREATE TYPE public.money AS ENUM ('yes');
CREATE TYPE public.int4 AS ENUM ('yes');
CREATE TYPE public.text AS ENUM ('yes');
CREATE TABLE shop.n(id integer PRIMARY KEY, plain pg_catalog.text, value text, amount money, state public.money, e public.int4, t public.text);
`
	ddl := pgSchemaDDL(t, sql)
	require.Contains(t, ddl, `"amount" money`)
	require.Contains(t, ddl, `"state" public.money`)
	require.NotContains(t, ddl, "public.pg_catalog")
	require.NotContains(t, ddl, `"id" public.`)
	require.NotContains(t, ddl, `"value" public.`)
	require.Contains(t, ddl, `"e" public.int4`)
	require.Contains(t, ddl, `"t" public.text`)
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresEnumCasts(t *testing.T) {
	const sql = `
CREATE SCHEMA shop;
CREATE TYPE mood AS ENUM ('yes','no');
CREATE TABLE shop.users(x mood DEFAULT 'yes'::mood CHECK (x <> 'no'::mood));
CREATE VIEW shop.v AS SELECT 'yes'::mood AS m FROM shop.users;
`
	ddl := pgSchemaDDL(t, sql)
	require.Equal(t, 3, strings.Count(ddl, "::public.mood"), ddl)
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresEnumSourceKeys(t *testing.T) {
	p := newPostgresParser()
	base := writeTemp(t, `
CREATE TYPE "My.Mood" AS ENUM ('yes');
CREATE TABLE items (m "My.Mood"[]);
CREATE VIEW moods AS SELECT 'yes'::"My.Mood" AS m;
`)
	extra := writeTemp(t, `CREATE SCHEMA shop;`)
	for _, files := range [][]string{{base, extra}, {base}} {
		cat, err := p.ParseSchema(files)
		require.NoError(t, err)
		col := cat.FindTable("items").Columns[0]
		require.Equal(t, "My.Mood", col.Type)
		require.Equal(t, "My.Mood", cat.Schemas[0].Views[0].Columns[0].Type)
		if len(files) > 1 {
			require.Equal(t, `public."My.Mood"[]`, col.FullType)
		} else {
			require.Equal(t, `"My.Mood"[]`, col.FullType)
		}
	}
}

func TestPostgresEscapedEnumAndViewAliases(t *testing.T) {
	const sql = `
CREATE SCHEMA shop;
CREATE TYPE "m""ood'\test" AS ENUM ('ok');
CREATE TABLE shop.users (x "m""ood'\test" DEFAULT 'ok'::"m""ood'\test");
CREATE VIEW shop.roster ("new""title") AS SELECT * FROM shop.users;
`
	ddl := pgSchemaDDL(t, sql)
	require.Contains(t, ddl, `"x" public."m""ood'\test" DEFAULT 'ok'::public."m""ood'\test"`)
	require.Contains(t, ddl, `CREATE VIEW "shop"."roster" ("new""title") AS`)
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
}

func TestPostgresEnumLookupScope(t *testing.T) {
	tree, err := pg.Parse(`CREATE TABLE shop.items (
        qty integer, other pg_catalog.money, explicit public.mood,
        plain text, price money, state mood DEFAULT 'ok'::mood
    );`)
	require.NoError(t, err)
	p := newPostgresParser()
	enums := []*catalog.Enum{{Name: "money"}, {Name: "mood"}, {Name: "int4"}}
	require.NoError(t, p.qualifyPostgresEnums(tree.Stmts[0].Stmt, enums))
	require.Equal(t, map[string]bool{"money": true, "mood": false}, p.builtins)
	require.Len(t, p.implicitEnums, 2)
}

func TestSerialColumnAndEnum(t *testing.T) {
	for _, serial := range []string{"serial", "serial4", "smallserial", "serial2", "bigserial", "serial8"} {
		t.Run(serial, func(t *testing.T) {
			sql := fmt.Sprintf(`
CREATE SCHEMA shop;
CREATE TYPE public.%[1]s AS ENUM ('v');
CREATE TABLE shop.t (id %[1]s PRIMARY KEY, state public.%[1]s DEFAULT 'v'::%[1]s, old text);
ALTER TABLE shop.t ADD COLUMN extra %[1]s;
ALTER TABLE shop.t ALTER COLUMN old TYPE %[1]s USING old::%[1]s;
`, serial)
			ddl := pgSchemaDDL(t, sql)
			require.Contains(t, ddl, `"id" `+serial)
			require.Contains(t, ddl, `"extra" `+serial)
			require.Contains(t, ddl, `"state" public.`+serial+` DEFAULT 'v'::public.`+serial)
			require.Contains(t, ddl, `"old" public.`+serial)
			require.Equal(t, ddl, pgSchemaDDL(t, ddl))
		})
	}
}

func TestSerialEnumAlterType(t *testing.T) {
	const sql = `
CREATE TYPE public.serial AS ENUM ('v');
CREATE TABLE t (id serial, state text, history public.serial[]);
ALTER TABLE t ALTER COLUMN state TYPE serial USING state::serial;`
	ddl := pgSchemaDDL(t, sql)
	require.Contains(t, ddl, `"id" serial NOT NULL`)
	require.Contains(t, ddl, `"state" public.serial`)
	require.Contains(t, ddl, `"history" public.serial[]`)
	require.Equal(t, ddl, pgSchemaDDL(t, ddl))
	_, err := newPostgresParser().ParseSchema([]string{writeTemp(t, sql+"ALTER TABLE t ADD COLUMN bad serial[];")})
	require.ErrorContains(t, err, "array of serial")
}
