ANTLR := antlr-4.13.1-complete.jar
JAVA ?= java

sqlite_parser.go: SQLiteLexer.g4 SQLiteParser.g4 $(ANTLR) Makefile
	$(JAVA) -jar $(ANTLR) -Dlanguage=Go -package sqliteparser SQLiteLexer.g4 SQLiteParser.g4
	# ANTLR adds a dummy goto after return to keep unused labels legal.
	# Drop only that jump and labels with no real error path.
	awk '/^func / { used = 0 } \
	     /goto errorExit \/\/ Trick to prevent compiler error/ { next } \
	     /goto errorExit/ { used = 1 } \
	     /^errorExit:$$/ && !used { next } \
	     { print }' $@ > $@.tmp && mv $@.tmp $@
	gofmt -w sqlite_lexer.go sqlite_parser.go sqliteparser_base_listener.go sqliteparser_listener.go

$(ANTLR):
	curl -fsSLO https://www.antlr.org/download/$@
