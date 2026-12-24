package lexer

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Dialect represents the SQL dialect for tokenization.
type Dialect string

const (
	DialectPostgreSQL Dialect = "postgresql"
	DialectMySQL      Dialect = "mysql"
	DialectSQLite     Dialect = "sqlite"
)

// Tokenize ignores whitespace outside literals, quoted identifiers and comments.
func Tokenize(sql string, dialect Dialect) ([]Token, error) {
	tokens, _, err := TokenizeFile(sql, dialect)
	return tokens, err
}

// Statements preserves the original SQL lines for metadata analysis, without
// formatter-only restrictions on adjacent PostgreSQL literals. Ignore empty
// statements and trailing comments that have no following statement.
func Statements(sql string, dialect Dialect) ([]string, error) {
	tokens, separators, err := tokenizeFile(sql, dialect, false)
	if err != nil {
		return nil, err
	}
	statements := make([]string, 0, len(separators)+1)
	start := 0
	hasSQL := false
	for _, tok := range tokens {
		switch tok.Type {
		case COMMENT:
		case SEMICOLON, EOF:
			end := len(sql)
			if tok.Type == SEMICOLON {
				end, separators = separators[0], separators[1:]
			}
			if hasSQL {
				statements = append(statements, sql[start:end])
			}
			start, hasSQL = end+1, false
		default:
			hasSQL = true
		}
	}
	return statements, nil
}

// TokenizeFile also returns the byte offsets of statement separators. Use the
// reader position, since tokens can contain normalized keywords and operators.
func TokenizeFile(sql string, dialect Dialect) ([]Token, []int, error) {
	return tokenizeFile(sql, dialect, true)
}

func tokenizeFile(sql string, dialect Dialect, format bool) ([]Token, []int, error) {
	if !utf8.ValidString(sql) {
		return nil, nil, errors.New("invalid UTF-8 in SQL")
	}
	src := strings.NewReader(sql)
	t := tokenizer{r: bufio.NewReader(src), dialect: dialect}
	var tokens []Token
	var separators []int
	var previous TokenType
	for {
		token, err := t.scan()
		if err != nil {
			return nil, nil, fmt.Errorf("tokenizer error: %w", err)
		}
		switch token.Type {
		case WHITESPACE, NEWLINE, TAB:
			continue
		case SEMICOLON:
			separators = append(separators, len(sql)-src.Len()-t.r.Buffered()-1)
		case EOF:
			return append(tokens, token), separators, nil
		}
		// PostgreSQL concatenates adjacent quoted strings only when separated
		// by a newline. The formatter cannot safely normalize that whitespace.
		if format && dialect == DialectPostgreSQL && previous == STRING && token.Type == STRING && strings.HasPrefix(token.Value, "'") {
			return nil, nil, errors.New("cannot reflow adjacent PostgreSQL literals")
		}
		if token.Type != COMMENT {
			previous = token.Type
		}
		tokens = append(tokens, token)
	}
}

// tokenizer holds a working buffer to process and defines functions to execute against it
type tokenizer struct {
	r       *bufio.Reader
	dialect Dialect
}

// scan reads the first character of the buffer and, depending on it, proceeds to read additional ones until a
// full token is detected and returns it
func (t *tokenizer) scan() (Token, error) {
	// Peek if next characters represent a valid comparator. If so, read the according amount of bytes
	// from the buffer and return comparator token
	if comparatorNext, _ := peekComparator(t.r); comparatorNext != "" {
		for i := len(comparatorNext); i > 0; i-- {
			_, _, _ = t.r.ReadRune()
		}
		return Token{Type: COMPARATOR, Value: comparatorNext}, nil
	}

	// Read first character from buffer
	ch, _, errCh := t.r.ReadRune()
	if errCh != nil {
		if errors.Is(errCh, io.EOF) {
			return Token{Type: EOF, Value: "EOF"}, nil
		}
		return Token{}, errCh
	}

	// Prepare buffer for token and write read character to it
	var buf bytes.Buffer
	buf.WriteRune(ch)

	// Decide character, create and return token
	switch {
	case isWhitespace(ch):
		return Token{Type: WHITESPACE, Value: buf.String()}, nil

	case isNewline(ch):
		return Token{Type: NEWLINE, Value: buf.String()}, nil

	case isTab(ch):
		return Token{Type: TAB, Value: buf.String()}, nil

	case ch == '[' && t.dialect == DialectSQLite:
		return t.readQuoted(&buf, ']', IDENT, false)
	case ch == '"' && t.dialect == DialectMySQL:
		return t.readQuoted(&buf, ch, STRING, true)
	case ch == '"' || (isBacktick(ch) && t.dialect != DialectPostgreSQL):
		return t.readQuoted(&buf, ch, IDENT, false)
	case isSingleQuote(ch):
		return t.readQuoted(&buf, ch, STRING, t.dialect == DialectMySQL)
	case ch == '#' && t.dialect == DialectMySQL:
		return t.readComment(&buf, true)

	case t.dialect == DialectSQLite && (ch == ':' || ch == '@' || ch == '$'):
		return t.readSQLiteParameter(&buf)

	case isPunctuation(ch):

		// Punctuation characters are only comprised out of a single character, except for DOBLECOLON tokens.
		// In case of a double colon, the next character needs to be read too.
		if isColon(ch) {

			// Read next character if there is one
			nextCh, _, errNext := t.r.ReadRune()
			if errNext != nil {
				if errors.Is(errNext, io.EOF) { // Single colon was at the end of the string, which is okay
					return Token{Type: COLON, Value: buf.String()}, nil
				} else {
					return Token{}, errNext
				}
			}

			// Return colon or double colon token, depending on situation. Unread last character if necessary
			if isColon(nextCh) {
				return Token{Type: DOUBLECOLON, Value: fmt.Sprintf("%s%s", buf.String(), string(nextCh))}, nil
			} else {
				_ = t.r.UnreadRune() // Revert last read, because it belonged to the next token
				return Token{Type: COLON, Value: buf.String()}, nil
			}
		}

		// Lookup other token type in punctuation map
		if ttype, ok := punctuationMap[buf.String()]; ok {
			return Token{Type: ttype, Value: buf.String()}, nil
		}

		// Return with error in case of unexpected value
		return Token{}, fmt.Errorf("invalid punctuation value: %v", buf.String())

	case isSlash(ch) && t.peekSubsequent(isAsterisk):
		return t.readComment(&buf, false)
	case isSlash(ch) && t.peekSubsequent(isSlash), isDash(ch) && t.peekSubsequent(isDash):
		return t.readComment(&buf, true)
	case isDash(ch) && t.peekJsonArrow(&buf):
		return Token{Type: COMPARATOR, Value: buf.String()}, nil

	case isDollarSign(ch) && t.dialect == DialectPostgreSQL:
		if quoted, err := t.readDollarQuote(&buf); err != nil {
			return Token{}, err
		} else if quoted {
			return Token{Type: STRING, Value: buf.String()}, nil
		}
	}

	// Read subsequent characters until value is complete
	comparator := ""
	var comparatorErr error
	for {

		// Stop if next character starts comparator sequence. But only if previous check didn't return
		// an invalid comparator sequence, otherwise an invalid comparator might turn into a valid one
		// after reading further bytes. For example, ~~~ might be understood as ~~. An input like 'a~~~1'
		// would be interpreted as 'a~ ~~1'.
		if comparatorErr == nil {
			comparator, comparatorErr = peekComparator(t.r)
			if comparator != "" {
				break // Nothing was read yet, no need to unread
			}
		}

		// Read next character
		chNext, _, errNext := t.r.ReadRune()
		if errNext != nil {
			if errors.Is(errNext, io.EOF) {
				break
			} else {
				return Token{}, errNext
			}
		}

		// Keep prefixes attached to the quote. An operator may precede a
		// literal with no whitespace, e.g. 'x'||E'it\'s'.
		if isSingleQuote(chNext) || chNext == '"' {
			if ok, escape := t.literalPrefix(buf.String(), chNext); ok {
				buf.WriteRune(chNext)
				return t.readQuoted(&buf, chNext, STRING, escape)
			}
		}

		// Look for the next token even without intervening whitespace.
		last := buf.Bytes()[buf.Len()-1]
		if (chNext == '$' && t.dialect == DialectPostgreSQL && !isTagChar(last)) ||
			(t.dialect == DialectSQLite && (chNext == '@' || chNext == '$' && !isTagChar(last) && last != '$')) ||
			isPunctuation(chNext) || isSingleQuote(chNext) || chNext == '"' || isBacktick(chNext) ||
			isWhitespace(chNext) || isNewline(chNext) || isTab(chNext) || isDash(chNext) ||
			(chNext == '#' && t.dialect == DialectMySQL) || isSlash(chNext) {
			_ = t.r.UnreadRune()
			break
		}

		// Consume the sign of an exponent before '-' can start a new token.
		buf.WriteRune(chNext)
		if chNext == 'e' || chNext == 'E' {
			t.readExponentSign(&buf)
		}
	}

	// Prepare default lookup key and token value
	key := strings.ToUpper(buf.String())
	val := key

	// Sanitize key and value, if they include a target operator '.'.
	// If token value contains period, it's specifying a target, e.g. a table. Put that aside for the lookup.
	if strings.Contains(buf.String(), ".") {
		slice := strings.Split(buf.String(), ".")
		key = strings.ToUpper(slice[len(slice)-1])
		val = strings.Join(slice[:len(slice)-1], ".") + "." + key
	}

	// Check if value is function name, indicated by a lookup match and a subsequent parenthesis
	if ttype, ok := functionMap[key]; ok {
		if ttype == FUNCTION && t.peekSubsequent(isParenthesisStart) {
			return Token{Type: FUNCTION, Value: val}, nil
		}
	}

	// Check if value is keyword. Subsequent parenthesis would not indicate a function but a sub query.
	if ttype, ok := keywordMap[val]; ok { // Use val instead of key, because "." should not be splitted for keyword lookups!

		// Ambiguous edge case. Table name might (such as "user") might collide with Postgres'
		// parenthesis-less function "USER". To address ambiguity, Postgres clients must put "user" into
		// double quotes. However, in other databases this ambiguity does not exist, so clients would never
		// double quote in this situation. By default, these function keywords are enabled and handled as such.
		// Function keywords (e.g. CURRENT_DATE, USER) only exist in PostgreSQL.
		// In other dialects, treat them as regular identifiers.
		if ttype == FUNCTIONKEYWORD && t.dialect != DialectPostgreSQL {
			return Token{Type: IDENT, Value: buf.String()}, nil
		}

		// Return keyword token
		return Token{Type: ttype, Value: val}, nil // Return looked-up token type
	}

	// Return IDENT token type without any sanitization, since it's neither a keyword nor a function
	return Token{Type: IDENT, Value: buf.String()}, nil
}

// peekSubsequent looks into the subsequent characters searching for a certain follow-up character but
// reverts all read characters at the end.
func (t *tokenizer) peekSubsequent(isCharacter func(ch rune) bool) bool {
	// Unread character at the end
	defer func() {
		_ = t.r.UnreadRune()
	}()

	// Read character
	nextCh, _, errNext := t.r.ReadRune()
	if errNext != nil {
		return false
	}

	// Evaluate character or, if necessary, step into recursive call to check subsequent character
	if isCharacter(nextCh) {
		return true
	} else {
		return false
	}
}

func (t *tokenizer) readExponentSign(buf *bytes.Buffer) {
	// The mantissa can end in a decimal point, e.g. 1.e-2.
	last := buf.Bytes()[buf.Len()-2]
	if last != '.' && (last < '0' || last > '9') {
		return
	}
	next, _ := t.r.Peek(2)
	if len(next) == 2 && (next[0] == '-' || next[0] == '+') && next[1] >= '0' && next[1] <= '9' {
		buf.WriteByte(next[0])
		_, _ = t.r.Discard(1)
	}
}

func (t *tokenizer) literalPrefix(word string, quote rune) (ok, escape bool) {
	prefix := strings.ToUpper(word)
	// PostgreSQL's U& ends with an operator character itself.
	if before, ok := strings.CutSuffix(prefix, "U&"); ok && t.dialect == DialectPostgreSQL &&
		(before == "" || !isTagChar(before[len(before)-1]) && before[len(before)-1] != '$') {
		return true, false
	}
	if i := strings.LastIndexAny(prefix, "+-*/<>=~!@#%^&|?"); i >= 0 {
		prefix = prefix[i+1:]
	}
	if t.dialect == DialectMySQL && strings.HasPrefix(prefix, "_") {
		return true, true
	}
	if !isSingleQuote(quote) {
		return false, false
	}
	if t.dialect == DialectPostgreSQL && prefix == "E" {
		return true, true
	}
	return prefix == "B" || prefix == "X" || prefix == "N", t.dialect == DialectMySQL
}

// A doubled delimiter escapes itself, except in SQLite bracket identifiers.
func (t *tokenizer) readQuoted(buf *bytes.Buffer, end rune, kind TokenType, backslash bool) (Token, error) {
	for {
		ch, _, err := t.r.ReadRune()
		if err != nil {
			return Token{}, errors.New("unterminated quoted token")
		}
		buf.WriteRune(ch)
		if backslash && ch == '\\' {
			escaped, _, err := t.r.ReadRune()
			if err != nil {
				return Token{}, errors.New("unterminated escape sequence")
			}
			buf.WriteRune(escaped)
		} else if ch == end {
			if next, _ := t.r.Peek(1); end == ']' || len(next) == 0 || rune(next[0]) != end {
				return Token{Type: kind, Value: buf.String()}, nil
			}
			_, _ = t.r.Discard(1)
			buf.WriteRune(end)
		}
	}
}

func (t *tokenizer) readComment(buf *bytes.Buffer, line bool) (Token, error) {
	if line {
		for {
			ch, _, err := t.r.ReadRune()
			// SQLite and MySQL keep a bare carriage return inside the comment.
			if errors.Is(err, io.EOF) || ch == '\n' || (ch == '\r' && t.dialect == DialectPostgreSQL) {
				break
			}
			if err != nil {
				return Token{}, err
			}
			buf.WriteRune(ch)
		}
		return Token{Type: COMMENT, Value: buf.String()}, nil
	}
	_, _ = t.r.Discard(1) // consume the opening '*'
	buf.WriteByte('*')
	for depth := 1; depth > 0; {
		ch, err := t.r.ReadByte()
		if err != nil {
			return Token{}, errors.New("unterminated block comment")
		}
		buf.WriteByte(ch)
		if ch == '*' && t.peekSubsequent(isSlash) {
			_, _ = t.r.Discard(1)
			buf.WriteByte('/')
			depth--
		} else if ch == '/' && t.dialect == DialectPostgreSQL && t.peekSubsequent(isAsterisk) {
			_, _ = t.r.Discard(1)
			buf.WriteByte('*')
			depth++
		}
	}
	return Token{Type: COMMENT, Value: buf.String()}, nil
}

func isPunctuation(ch rune) bool {
	_, is := punctuationMap[string(ch)]
	return is
}

func isNewline(ch rune) bool {
	return ch == '\n' || ch == '\r' || ch == '\f'
}

func isWhitespace(ch rune) bool {
	return ch == ' ' || ch == '　'
}

func isTab(ch rune) bool {
	return ch == '\t'
}

func isColon(ch rune) bool {
	return ch == ':'
}

func isParenthesisStart(ch rune) bool {
	return ch == '('
}

func isSingleQuote(ch rune) bool {
	return ch == '\''
}

func isSlash(ch rune) bool {
	return ch == '/'
}

func isDash(ch rune) bool {
	return ch == '-'
}

func isAsterisk(ch rune) bool {
	return ch == '*'
}

func isGreaterThan(ch rune) bool {
	return ch == '>'
}

// peekJsonArrow checks if the upcoming characters form a JSON arrow operator (-> or ->>),
// optionally skipping whitespace between `-` and `>`. If found, writes the arrow chars
// to buf (which must already contain `-`) and returns true.
// Uses Peek to avoid consuming characters on failure.
func (t *tokenizer) peekJsonArrow(buf *bytes.Buffer) bool {
	// Peek ahead to find '>' past optional whitespace
	peekLen := 1
	for {
		b, err := t.r.Peek(peekLen)
		if err != nil {
			return false
		}
		ch := rune(b[peekLen-1])
		if isWhitespace(ch) || isTab(ch) {
			peekLen++
			continue
		}
		if ch == '>' {
			// Found '->' pattern. Consume all peeked bytes.
			for range peekLen {
				_, _, _ = t.r.ReadRune()
			}
			buf.WriteRune('>')
			// Check for ->> (double arrow)
			if t.peekSubsequent(isGreaterThan) {
				gt2, _, _ := t.r.ReadRune()
				buf.WriteRune(gt2)
			}
			return true
		}
		// Not '>' — don't consume anything
		return false
	}
}

func isBacktick(ch rune) bool {
	return ch == '`'
}

func isDollarSign(ch rune) bool {
	return ch == '$'
}

// Keep the sigil and the case-sensitive name together. SQLite also accepts
// Tcl-style namespaces and a parenthesized suffix such as $item::key(a;b).
func (t *tokenizer) readSQLiteParameter(buf *bytes.Buffer) (Token, error) {
	for {
		next, _ := t.r.Peek(2)
		switch {
		case len(next) > 0 && (isTagChar(next[0]) || next[0] == '$'):
			buf.WriteByte(next[0])
			_, _ = t.r.Discard(1)
		case len(next) == 2 && next[0] == ':' && next[1] == ':':
			buf.WriteString("::")
			_, _ = t.r.Discard(2)
		case len(next) > 0 && next[0] == '(' && buf.Len() > 1:
			for {
				ch, err := t.r.ReadByte()
				if err != nil || strings.IndexByte(" \t\r\n\f", ch) >= 0 {
					return Token{}, errors.New("invalid SQLite parameter suffix")
				}
				buf.WriteByte(ch)
				if ch == ')' {
					return Token{Type: IDENT, Value: buf.String()}, nil
				}
			}
		default:
			return Token{Type: IDENT, Value: buf.String()}, nil
		}
	}
}

// A leading $ can also be a parameter such as $1. Keep any consumed
// identifier bytes in buf when the spelling isn't a dollar quote.
func (t *tokenizer) readDollarQuote(buf *bytes.Buffer) (bool, error) {
	for {
		ch, err := t.r.ReadByte()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if ch == '$' {
			buf.WriteByte(ch)
			break
		}
		if !isTagChar(ch) || (buf.Len() == 1 && ch >= '0' && ch <= '9') {
			_ = t.r.UnreadByte()
			return false, nil
		}
		buf.WriteByte(ch)
	}
	tag := buf.Bytes()
	for {
		ch, err := t.r.ReadByte()
		if err != nil {
			return false, errors.New("unterminated dollar-quoted string")
		}
		buf.WriteByte(ch)
		if ch == '$' && bytes.HasSuffix(buf.Bytes()[len(tag):], tag) {
			return true, nil
		}
	}
}

func isTagChar(ch byte) bool {
	return ch >= utf8.RuneSelf || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_'
}
