package bun

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestDetectBunShellOpaqueInput(t *testing.T) {
	type scriptCase struct {
		name    string
		command string
		want    bool
	}
	cases := []scriptCase{
		{
			name:    "function conditional brace operand cannot expose its body",
			command: `prepare() { [[ ready && } ]]; bun test; }; printf done`,
		},
		{
			name:    "function conditional preserves genuine following command",
			command: `prepare() { [[ ready && } ]]; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "continued function conditional keeps brace operand opaque",
			command: "prepare() { [\\\n[ \tready &\\\n& } ]\\\n]; bun test; }; printf done",
		},
		{
			name:    "continued function conditional preserves following command",
			command: "prepare() { [\\\n[ \tready &\\\n& } ]\\\n]; bun test; }; bun test",
			want:    true,
		},
		{
			name:    "conditional in command substitution preserves outer command",
			command: `printf '%s' "$([[ ready && function ]]; printf ready)"; bun test`,
			want:    true,
		},
		{
			name:    "function conditional argument is not a reserved word",
			command: `prepare() { printf [[; :; }; bun test`,
			want:    true,
		},
		{
			name:    "quoted conditional opener remains a function argument",
			command: `prepare() { printf '[['; bun test; }; printf done`,
		},
		{
			name:    "conditional terminator suffix cannot expose function body",
			command: `prepare() { [[ ready && } ]]suffix; bun test; }; bun test`,
		},
		{
			name:    "unclosed function conditional rejects apparent outer command",
			command: `prepare() { [[ ready && } ; bun test; }; bun test`,
		},
		{
			name:    "input substitution hash suffix preserves following command",
			command: `printf '%s' "$(printf '%s' <(:)#)"; bun test`,
			want:    true,
		},
		{
			name:    "unquoted process substitution suffix preserves outer command",
			command: `printf '%s' <(:)#; bun test`,
			want:    true,
		},
		{
			name:    "adjacent process substitutions share their suffix boundary",
			command: `printf '%s' "$(printf '%s' <(:)>(:)#)"; bun test`,
			want:    true,
		},
		{
			name:    "process substitution following a literal word retains suffix",
			command: `printf '%s' "$(printf '%s' prefix<(:)#)"; bun test`,
			want:    true,
		},
		{
			name:    "unclosed process substitution suffix quote stays conservative",
			command: `printf '%s' "$(printf '%s' <(:)'suffix#)"; bun test`,
		},
		{
			name:    "output substitution hash suffix preserves following command",
			command: `printf '%s' "$(printf '%s' >(:)#)"; bun test`,
			want:    true,
		},
		{
			name:    "process substitution payload is not an outer command",
			command: `printf '%s' "$(printf '%s' <(bun test)#)"; printf done`,
		},
		{
			name:    "quoted process substitution suffix preserves following command",
			command: `printf '%s' "$(printf '%s' >(:)'suffix'#)"; bun test`,
			want:    true,
		},
		{
			name:    "continued input substitution opener preserves word",
			command: "printf '%s' \"$(printf '%s' <\\\n(:)#)\"; bun test",
			want:    true,
		},
		{
			name:    "continued output substitution hash suffix remains literal",
			command: "printf '%s' \"$(printf '%s' >(:)\\\n#)\"; bun test",
			want:    true,
		},
		{
			name:    "space after process substitution starts a real comment",
			command: "printf '%s' \"$(printf '%s' <(:) # ); bun test\nprintf ready)\"; printf done",
		},
		{
			name:    "process substitution comment preserves genuine outer command",
			command: "printf '%s' \"$(printf '%s' >(:) # ); bun test\nprintf ready)\"; bun test",
			want:    true,
		},
		{
			name:    "process substitution word consumes command position",
			command: `printf '%s' "$(<(:)# case)"; bun test`,
			want:    true,
		},
		{
			name:    "actual redirect with process target preserves compound rejection",
			command: `printf '%s' "$(< <(:)# case x in x) :;; y) bun test;; esac)"; printf done`,
		},
		{
			name:    "actual redirect with process target preserves outer command",
			command: `printf '%s' "$(< <(:)# printf ready)"; bun test`,
			want:    true,
		},
		{
			name:    "function process substitution suffix keeps body opaque",
			command: `prepare() { printf '%s' <(:)#; bun test; }; printf done`,
		},
		{
			name:    "function process substitution suffix preserves outer command",
			command: `prepare() { printf '%s' >(:)#; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "conditional logical operator preserves following command",
			command: `[[ ready && function ]]; bun test`,
			want:    true,
		},
		{
			name:    "conditional logical operator cannot expose command operand",
			command: `[[ ready && bun test ]]; printf done`,
		},
		{
			name:    "nested conditional grouping preserves following command",
			command: `[[ ( ready || function ) && ! missing ]]; bun test`,
			want:    true,
		},
		{
			name:    "quoted conditional terminator remains an operand",
			command: `[[ ready && ']]; bun test; #' ]]; printf done`,
		},
		{
			name:    "quoted conditional operand preserves following command",
			command: `[[ ready && ']]; bun test; #' ]]; bun test`,
			want:    true,
		},
		{
			name:    "conditional parameter operand retains its own terminator",
			command: `[[ ready && ${VALUE:-']] ; bun test; #'} ]]; printf done`,
		},
		{
			name:    "conditional parameter operand preserves following command",
			command: `[[ ready && ${VALUE:-']] ; bun test; #'} ]]; bun test`,
			want:    true,
		},
		{
			name:    "conditional arithmetic operand retains its own terminator",
			command: `[[ ready && $((VALUES[']] ; bun test; #'])) ]]; printf done`,
		},
		{
			name:    "conditional arithmetic operand preserves following command",
			command: `[[ ready && $((VALUES[']] ; bun test; #'])) ]]; bun test`,
			want:    true,
		},
		{
			name:    "conditional process substitution rejects unsupported heredoc",
			command: "[[ -e <(cat <<EOF\n) ]]; bun test;\nEOF\n) ]]",
		},
		{
			name:    "conditional process substitution rejects unsupported compound command",
			command: `[[ -e <(case x in x) ]]; bun test;; esac) ]]`,
		},
		{
			name:    "conditional process substitution comment cannot expose command",
			command: "[[ -e <(printf ready # ) ]]; bun test;\nprintf ready) ]]",
		},
		{
			name:    "conditional process substitution preserves following command",
			command: `[[ -e <(printf ready) ]]; bun test`,
			want:    true,
		},
		{
			name:    "nested conditional process substitutions preserve following command",
			command: `printf '%s' "$([[ ( -e <(printf ready) && -e >(cat) ) ]])"; bun test`,
			want:    true,
		},
		{
			name:    "function conditional process substitution heredoc stays conservative",
			command: "prepare() { [[ -e <(cat <<EOF\n) ]]; }; bun test;\nEOF\n) ]]; }",
		},
		{
			name:    "unclosed conditional rejects apparent command",
			command: `[[ ready && function; bun test`,
		},
		{
			name:    "unclosed conditional quote rejects apparent command",
			command: `[[ ready && ']]; bun test`,
		},
		{
			name:    "unterminated conditional rejects earlier command",
			command: `bun test; [[ ready || missing`,
		},
		{
			name:    "double quoted parameter ANSI ambiguity remains opaque",
			command: `printf '%s\n' "${VALUE:-$'example\'}"; bun test; # text'}"; printf done`,
		},
		{
			name:    "double quoted parameter ANSI ambiguity rejects later command",
			command: `printf '%s\n' "${VALUE:-$'example\'}"; bun test; # text'}"; bun test`,
		},
		{
			name:    "literal dollar before parameter apostrophe stays compatible",
			command: `printf '%s\n' "${VALUE:-price $5 isn't fixed}"; bun test`,
			want:    true,
		},
		{
			name:    "ordinary double quoted ANSI spelling remains literal",
			command: `printf '%s\n' "$'example"; bun test`,
			want:    true,
		},
		{
			name:    "unquoted parameter ANSI operand keeps command text opaque",
			command: `printf '%s\n' ${VALUE:-$'example\'}; bun test; # text'}; printf done`,
		},
		{
			name:    "unquoted parameter ANSI operand preserves following command",
			command: `printf '%s\n' ${VALUE:-$'example\'}; bun test; # text'}; bun test`,
			want:    true,
		},
		{
			name:    "nested quoted parameter ANSI ambiguity remains opaque",
			command: `printf '%s\n' "${VALUE:-${OTHER:-$'example\'}"; bun test; # text'}}"; bun test`,
		},
		{
			name:    "continued dollar parameter ANSI ambiguity remains opaque",
			command: "printf '%s\\n' \"${VALUE:-$\\\n'example\\'}\"; bun test; # text'}\"; printf done",
		},
		{
			name:    "unterminated quoted parameter ANSI operand remains opaque",
			command: `printf '%s\n' "${VALUE:-$'example}"; bun test`,
		},
		{
			name:    "length array subscript keeps quoted command text opaque",
			command: `declare -A a; printf '%s\n' "${#a['}"; bun test; # ']}"; printf done`,
		},
		{
			name:    "literal command after length array subscript",
			command: `declare -A a; printf '%s\n' "${#a['}"; bun test; # ']}"; bun test`,
			want:    true,
		},
		{
			name:    "length of special parameter preserves following command",
			command: `printf '%s\n' "${#}" "${##}" "${#@}" "${#*}"; bun test`,
			want:    true,
		},
		{
			name:    "literal command after indirect array subscript",
			command: `printf '%s\n' "${!a['}"; bun test; # ']}"; bun test`,
			want:    true,
		},
		{
			name:    "indirect array subscript keeps quoted command text opaque",
			command: `printf '%s\n' "${!a['}"; bun test; # ']}"; printf done`,
		},
		{
			name:    "numeric descriptor heredoc keeps literal Bun command",
			command: "bun test 0<<'EOF'\ninput\nEOF\n",
			want:    true,
		},
		{
			name:    "ordinary heredoc keeps literal Bun command",
			command: "bun test <<'EOF'\ninput\nEOF\n",
			want:    true,
		},
		{
			name:    "numeric descriptor queued heredocs retain quoting modes",
			command: "cat 3<<ONE 12<<-'TWO'\ntext \\\nONE\nbun test\nONE\n\ttext \\\n\tTWO\nbun test",
			want:    true,
		},
		{
			name:    "numeric descriptor unquoted delimiter joins continuation",
			command: "cat 3<<EOF\nE\\\nOF\nbun test",
			want:    true,
		},
		{
			name:    "numeric descriptor quoted delimiter does not join continuation",
			command: "cat 3<<'EOF'\nE\\\nOF\nbun test\nEOF\nprintf done",
		},
		{
			name:    "numeric descriptor heredoc inside function stays conservative",
			command: "prepare() { cat 3<<EOF\n}\nbun test\nEOF\n}; printf done",
		},
		{
			name:    "numeric descriptor heredoc inside substitution stays conservative",
			command: "printf '%s' \"$(cat 3<<EOF\n); bun test; (\nEOF\n)\"; printf done",
		},
		{
			name:    "pipe clobber operator retains bang redirect target",
			command: `>|! function prepare { :; bun test; }; printf done`,
		},
		{
			name:    "literal command after bang redirected function",
			command: `>|! function prepare { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "zsh foreach keeps keyword function body opaque",
			command: `foreach mode (native) function prepare { :; bun test; }; end; printf 'DONE\n'`,
		},
		{
			name:    "literal command after zsh foreach function",
			command: "foreach mode (native) function prepare { :; bun test; }; end\nbun test",
			want:    true,
		},
		{
			name:    "foreach preserves ordinary function argument",
			command: "foreach mode (native) printf '%s\\n' function; end\nbun test",
			want:    true,
		},
		{
			name:    "later zsh short conditional branch keeps function body opaque",
			command: `if (false) { :; } else { function prepare { :; bun test; }; }; printf 'DONE\n'`,
		},
		{
			name:    "literal command after later short conditional function",
			command: "if (false) { :; } else { function prepare { :; bun test; }; }\nbun test",
			want:    true,
		},
		{
			name:    "later short conditional preserves ordinary function argument",
			command: "if (false) { :; } else { printf '%s\\n' function; }\nbun test",
			want:    true,
		},
		{
			name:    "later short elif branch keeps function body opaque",
			command: `if (false) { :; } elif (true) { function prepare { :; bun test; }; }; printf done`,
		},
		{
			name:    "literal command after later short elif function",
			command: "if (false) { :; } elif (true) { function prepare { :; bun test; }; }\nbun test",
			want:    true,
		},
		{
			name:    "quoted substring arithmetic keeps array subscript text opaque",
			command: `unset VALUE; printf '%s\n' "${VALUE:arr['}"; bun test; # ']}"; printf 'AFTER\n'`,
		},
		{
			name:    "literal command after quoted substring arithmetic",
			command: `unset VALUE; printf '%s\n' "${VALUE:arr['}"; bun test; # ']}"; bun test`,
			want:    true,
		},
		{
			name:    "quoted parameter array subscript keeps command text opaque",
			command: `printf '%s\n' "${VALUES['}"; bun test; # ']}"; printf done`,
		},
		{
			name:    "literal command after quoted parameter array subscript",
			command: `printf '%s\n' "${VALUES['}"; bun test; # ']}"; bun test`,
			want:    true,
		},
		{
			name:    "substring length arithmetic keeps nested array text opaque",
			command: `printf '%s\n' "${VALUE:0:INDICES[arr['}"; bun test; # ']]}"; printf done`,
		},
		{
			name:    "literal command after substring length arithmetic",
			command: `printf '%s\n' "${VALUE:0:INDICES[arr['}"; bun test; # ']]}"; bun test`,
			want:    true,
		},
		{
			name:    "unterminated arithmetic subscript rejects apparent command",
			command: `printf '%s\n' "${VALUE:arr['}"; bun test; # ]}"; bun test`,
		},
		{
			name:    "simple arithmetic substring preserves following command",
			command: `printf '%s\n' "${VALUE:1:2}"; bun test`,
			want:    true,
		},
		{
			name:    "zsh short for keeps keyword function body opaque",
			command: `for mode (native) function prepare { :; bun test; }; printf 'DONE\n'`,
		},
		{
			name:    "literal command after zsh short for function",
			command: "for mode (native) function prepare { :; bun test; }\nbun test",
			want:    true,
		},
		{
			name:    "short for preserves ordinary function argument",
			command: `for mode (native) printf '%s\n' function; bun test`,
			want:    true,
		},
		{
			name:    "newline after zsh disown starts a fresh command",
			command: ": &|\nbun test",
			want:    true,
		},
		{
			name:    "continuation does not form a zsh disown operator",
			command: ": &\\\n|\nbun test",
		},
		{
			name:    "function after zsh disown keeps body opaque",
			command: `: &| function prepare { :; bun test; }; printf done`,
		},
		{
			name:    "literal command after zsh disown function",
			command: ": &| function prepare { :; bun test; }\nbun test",
			want:    true,
		},
		{
			name:    "zsh nested quoted heredoc delimiter keeps body opaque",
			command: "for mode (native) :\ncat <<\"$(printf \"EOF\")\"\n$(printf EOF)\nbun test\n$(printf \"EOF\")\nprintf 'AFTER\\n'",
		},
		{
			name:    "shell dependent nested delimiter remains conservative",
			command: "cat <<\"$(printf \"EOF\")\"\n$(printf EOF)\nbun test\n$(printf \"EOF\")\nprintf 'AFTER\\n'",
		},
		{
			name:    "literal command after unambiguous double quoted substitution delimiter",
			command: "cat <<\"$(printf EOF)\"\npayload\n$(printf EOF)\nbun test",
			want:    true,
		},
		{
			name:    "single quoted nested delimiter preserves following command",
			command: "cat <<'$(printf \"EOF\")'\n$(printf EOF)\nbun test\n$(printf \"EOF\")\nbun test",
			want:    true,
		},
		{
			name:    "zsh short conditional keeps keyword function body opaque",
			command: `if (true) { function prepare { :; bun test; }; }; printf "DONE\n"; whence -w prepare`,
		},
		{
			name:    "literal command after zsh short conditional function",
			command: "if (true) { function prepare { :; bun test; }; }\nbun test",
			want:    true,
		},
		{
			name:    "short conditional preserves ordinary function argument",
			command: "if (true) { printf '%s\\n' function; }\nbun test",
			want:    true,
		},
		{
			name:    "newline after pipeline keyword function starts a fresh command",
			command: ": | function prepare { :; }\nbun test\nprintf \"DONE\\n\"",
			want:    true,
		},
		{
			name:    "newline after pipeline direct function starts a fresh command",
			command: ": | prepare() { :; }\nbun test",
			want:    true,
		},
		{
			name:    "pipeline keyword function preserves earlier Bun evidence across newline",
			command: "bun test | function prepare { :; }\nprintf done",
			want:    true,
		},
		{
			name:    "pipeline direct function preserves earlier Bun evidence across newline",
			command: "bun test | prepare() { :; }\nprintf done",
			want:    true,
		},
		{
			name:    "background keyword function preserves earlier Bun evidence across newline",
			command: "bun test & function prepare { :; }\nwait; printf done",
			want:    true,
		},
		{
			name:    "background direct function preserves earlier Bun evidence across newline",
			command: "bun test & prepare() { :; }\nwait; printf done",
			want:    true,
		},
		{
			name:    "arithmetic shaped heredoc delimiter and body are opaque",
			command: "cat <<''$[E; bun test; E]\n$[E\nbun test\n$[E; bun test; E]\nprintf \"AFTER\\n\"",
		},
		{
			name:    "literal command follows entire arithmetic shaped heredoc",
			command: "cat <<''$[E; bun test; E]\n$[E\nbun test\n$[E; bun test; E]\nbun test",
			want:    true,
		},
		{
			name:    "redirected keyword function keeps body opaque",
			command: `> /dev/null function prepare { :; bun test; }; printf "DONE\n"; whence -w prepare`,
		},
		{
			name:    "fd redirected keyword function keeps body opaque",
			command: `2>/dev/null 0</dev/null function prepare { :; bun test; }; printf done`,
		},
		{
			name:    "literal command after redirected keyword function",
			command: `> /dev/null function prepare { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "redirected ordinary function argument preserves outer command",
			command: `> /dev/null printf function; bun test`,
			want:    true,
		},
		{
			name:    "redirect target function is not a declaration",
			command: `printf ready > function; bun test`,
			want:    true,
		},
		{
			name:    "Bun command words can be function declaration names",
			command: `bun test prepare() { :; }; printf "DONE\n"; whence -w bun test prepare`,
		},
		{
			name:    "literal command after Bun named function declarations",
			command: `bun test prepare() { :; }; bun test`,
			want:    true,
		},
		{
			name:    "Bun named function declarations after pipeline are opaque",
			command: `printf ready | bun test prepare() { :; }; printf done`,
		},
		{
			name:    "function declaration preserves preceding Bun pipeline command",
			command: `bun test | prepare() { :; }; printf done`,
			want:    true,
		},
		{
			name:    "function declaration preserves preceding Bun background command",
			command: `bun test & prepare() { :; }; wait`,
			want:    true,
		},
		{
			name:    "Bash quoted replacement pattern keeps command text opaque",
			command: `x=value; printf '%s\n' "${x/'}"; : ); bun test; # '/}"; printf 'AFTER\n'`,
		},
		{
			name:    "literal command after Bash quoted replacement pattern",
			command: `x=value; printf '%s\n' "${x/'}"; : ); bun test; # '/}"; bun test`,
			want:    true,
		},
		{
			name:    "legacy arithmetic subscript keeps command text opaque",
			command: `typeset -A arr; arr['; bun test; ']=1; printf '%s\n' $[arr[; bun test; ]]; printf 'AFTER\n'`,
		},
		{
			name:    "literal command after legacy arithmetic subscript",
			command: `typeset -A arr; arr['; bun test; ']=1; printf '%s\n' $[arr[; bun test; ]]; bun test`,
			want:    true,
		},
		{
			name:    "double quoted legacy arithmetic subscript preserves outer command",
			command: `printf '%s\n' "$[arr[; bun test; ]]"; bun test`,
			want:    true,
		},
		{
			name:    "legacy arithmetic inside command substitution remains opaque",
			command: `printf '%s\n' "$(printf '%s\n' $[arr[; bun test; ]])"; printf done`,
		},
		{
			name:    "nested legacy arithmetic preserves outer command",
			command: `printf '%s\n' "$(printf '%s\n' $[arr[; bun test; ]])"; bun test`,
			want:    true,
		},
		{
			name:    "legacy arithmetic cannot close parameter expansion",
			command: `printf '%s\n' "${VALUE:-$[arr[}; bun test; ]]}"; printf done`,
		},
		{
			name:    "legacy arithmetic in parameter expansion preserves outer command",
			command: `printf '%s\n' "${VALUE:-$[arr[}; bun test; ]]}"; bun test`,
			want:    true,
		},
		{
			name:    "unclosed legacy arithmetic does not expose commands",
			command: `printf '%s\n' $[arr[; bun test;`,
		},
		{
			name:    "keyword function after repeat keeps body opaque",
			command: `repeat 1 function prepare { :; bun test; }; printf 'DONE\n'`,
		},
		{
			name:    "literal command after repeated keyword function",
			command: `repeat 1 function prepare { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "repeat preserves ordinary function argument",
			command: `repeat 1 printf function; bun test`,
			want:    true,
		},
		{
			name:    "keyword function after coproc keeps body opaque",
			command: `coproc function prepare { :; bun test; }; wait; printf 'DONE\n'`,
		},
		{
			name:    "literal command after coproc keyword function",
			command: `coproc function prepare { :; bun test; }; wait; bun test`,
			want:    true,
		},
		{
			name:    "coproc preserves ordinary function argument",
			command: `coproc printf function; wait; bun test`,
			want:    true,
		},
		{
			name:    "later function case pattern preserves outer command",
			command: `case x in x) :;; function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "first function case pattern preserves outer command",
			command: `case x in function) :;; x) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "function case selector remains data",
			command: `case function in function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "parenthesized function pattern preserves outer command",
			command: `case x in (x) :;; (function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "case pattern alternatives remain data",
			command: `case x in x) :;; function|bun|'bun test') :;; esac; printf done`,
		},
		{
			name:    "function pattern does not expose arm function body",
			command: `case x in x) :;; function) function prepare { :; bun test; };; esac; printf done`,
		},
		{
			name:    "literal command after function pattern arm definition",
			command: `case x in x) :;; function) function prepare { :; bun test; };; esac; bun test`,
			want:    true,
		},
		{
			name:    "empty parameter function after literal function pattern stays opaque",
			command: `case x in function) prepare() { :; bun test; };; esac; printf done`,
		},
		{
			name:    "ordinary function argument after literal function pattern",
			command: `case x in function) printf function;; esac; bun test`,
			want:    true,
		},
		{
			name:    "nested cases restore outer pattern position",
			command: `case x in x) case y in function) :;; y) :;; esac;; function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "nested case function bodies stay opaque",
			command: `case x in x) case y in function) function prepare { :; bun test; };; esac;; function) other() { :; bun test; };; esac; printf done`,
		},
		{
			name:    "nested empty case restores outer pattern position",
			command: `case x in x) case y in esac;; function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "last arm without terminator preserves outer command",
			command: `case x in function) :; esac; bun test`,
			want:    true,
		},
		{
			name:    "case argument does not open pattern state",
			command: `printf case x in function; bun test`,
			want:    true,
		},
		{
			name:    "continued function pattern and comments preserve outer command",
			command: "case x in\nx) :;;\n# next arm\nfunc\\\ntion) :;;\nesac\nbun test",
			want:    true,
		},
		{
			name:    "fallthrough pattern function remains data",
			command: `case x in x) :;& function) function prepare { :; bun test; };; esac; printf done`,
		},
		{
			name:    "fallthrough function pattern preserves outer command",
			command: `case x in x) :;& function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "retested function pattern preserves outer command",
			command: `case x in x) :;;& function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "zsh retested function pattern preserves outer command",
			command: `case x in x) :;| function) :;; esac; bun test`,
			want:    true,
		},
		{
			name:    "reserved word patterns cannot introduce command evidence",
			command: `case x in function) :;; case) :;; 'esac') :;; 'bun test') :;; esac; printf done`,
		},
		{
			name:    "comments before alternative pattern arms remain inert",
			command: "case x in\n# function) :; bun test\nx|function) :;; esac; printf done",
		},
		{
			name:    "parenthesized case arm keeps keyword function opaque",
			command: `case native in (native) function prepare { :; bun test; };; esac; printf 'DONE\n'`,
		},
		{
			name:    "literal command after parenthesized case arm function",
			command: `case native in (native) function prepare { :; bun test; };; esac; bun test`,
			want:    true,
		},
		{
			name:    "later parenthesized case arm keeps function opaque",
			command: `case native in (other) :;; (native) function prepare { :; bun test; };; esac; printf done`,
		},
		{
			name:    "parenthesized case arm preserves ordinary function argument",
			command: `case native in (native) printf function;; esac; bun test`,
			want:    true,
		},
		{
			name:    "zsh parenthesized argument preserves ordinary function argument",
			command: `printf '%s\n' (native) function; bun test`,
			want:    true,
		},
		{
			name:    "case words in arguments do not introduce function keyword",
			command: `printf case native in (native) function; bun test`,
			want:    true,
		},
		{
			name:    "empty array assignment preserves outer command",
			command: `FILES=(); bun test`,
			want:    true,
		},
		{
			name:    "nonempty array assignment preserves outer command",
			command: `FILES=(one); bun test`,
			want:    true,
		},
		{
			name:    "empty array with spaces is not a function",
			command: "FILES=( \\\n); env MODE=native bun test",
			want:    true,
		},
		{
			name:    "array values cannot supply command evidence",
			command: `FILES=(bun test); printf done`,
		},
		{
			name:    "associative assignment key cannot supply command evidence",
			command: `declare -A values; values[foo; bun test; bar]=ready; printf done`,
		},
		{
			name:    "associative assignment preserves genuine following command",
			command: `declare -A values; values[foo; bun test; bar]=ready; bun test`,
			want:    true,
		},
		{
			name:    "quoted assignment key retains bracket characters",
			command: `declare -A values; values["]; bun test; ["]=ready; printf done`,
		},
		{
			name:    "quoted assignment key preserves following command",
			command: `declare -A values; values["]; bun test; ["]=ready; bun test`,
			want:    true,
		},
		{
			name:    "parameter expanded assignment key keeps command text opaque",
			command: `declare -A values; values[${key:-']; bun test; ['}]=ready; printf done`,
		},
		{
			name:    "parameter expanded assignment key preserves following command",
			command: `declare -A values; values[${key:-']; bun test; ['}]=ready; bun test`,
			want:    true,
		},
		{
			name:    "command expanded assignment key keeps its own bracket scope",
			command: `declare -A values; values[$(printf '%s' ']; bun test; [')]=ready; printf done`,
		},
		{
			name:    "command expanded assignment key preserves following command",
			command: `declare -A values; values[$(printf '%s' ']; bun test; [')]=ready; bun test`,
			want:    true,
		},
		{
			name:    "nested assignment subscript keeps command text opaque",
			command: `declare -A values; values[indices["]; bun test; ["]]=ready; printf done`,
		},
		{
			name:    "nested assignment subscript preserves following command",
			command: `declare -A values; values[indices["]; bun test; ["]]=ready; bun test`,
			want:    true,
		},
		{
			name:    "arithmetic assignment key retains nested subscript scope",
			command: `values[$((1 + indices["]; bun test; ["]))]=ready; printf done`,
		},
		{
			name:    "arithmetic assignment key preserves following command",
			command: `values[$((1 + indices["]; bun test; ["]))]=ready; bun test`,
			want:    true,
		},
		{
			name:    "ANSI quoted assignment key retains escaped closing bracket",
			command: `declare -A values; values[$'\x5d; bun test; \x5b']=ready; printf done`,
		},
		{
			name:    "escaped assignment key bracket cannot expose commands",
			command: `declare -A values; values[foo\]; bun test; bar]=ready; printf done`,
		},
		{
			name:    "continued assignment key and append operator preserve command",
			command: "declare -A values; va\\\nlues[foo; bun test; bar]\\\n+\\\n=ready; bun test",
			want:    true,
		},
		{
			name:    "assignment append key cannot supply command evidence",
			command: `declare -A values; values[foo; bun test; bar]+=ready; printf done`,
		},
		{
			name:    "unclosed assignment key rejects apparent command",
			command: `declare -A values; values[foo; bun test; bar=ready`,
		},
		{
			name:    "unclosed assignment key quote rejects apparent command",
			command: `declare -A values; values["foo]; bun test; bar]=ready; bun test`,
		},
		{
			name:    "unclosed nested assignment subscript rejects apparent command",
			command: `values[indices[foo]; bun test; bar=ready; bun test`,
		},
		{
			name:    "unsupported assignment key expansion rejects apparent command",
			command: `values[$(case x in x) printf ready;; esac); bun test; bar]=ready; bun test`,
		},
		{
			name:    "function assignment key cannot close the function body",
			command: `prepare() { declare -A values; values[foo; }; bun test; bar]=ready; }; printf done`,
		},
		{
			name:    "function assignment key preserves genuine outer command",
			command: `prepare() { declare -A values; values[foo; }; bun test; bar]=ready; }; bun test`,
			want:    true,
		},
		{
			name:    "substitution assignment key cannot close the command scope",
			command: `printf '%s' "$(declare -A values; values[foo); bun test; bar]=ready)"; printf done`,
		},
		{
			name:    "substitution assignment key preserves genuine outer command",
			command: `printf '%s' "$(declare -A values; values[foo); bun test; bar]=ready)"; bun test`,
			want:    true,
		},
		{
			name:    "multiple assignment subscripts reject apparent command",
			command: `values[foo][bar; bun test; tail]=ready; bun test`,
		},
		{
			name:    "empty assignment subscript rejects apparent command",
			command: `values[]=ready; bun test`,
		},
		{
			name:    "ordinary bracket glob remains a supported Bun argument",
			command: `bun test cases[ab].test.ts`,
			want:    true,
		},
		{
			name:    "literal opening bracket glob preserves Bun command",
			command: `bun test cases[[]foo.test.ts`,
			want:    true,
		},
		{
			name:    "literal opening bracket glob without suffix preserves Bun command",
			command: `bun test cases[[]`,
			want:    true,
		},
		{
			name:    "negated literal opening bracket glob preserves Bun command",
			command: `bun test cases[![]foo.test.ts`,
			want:    true,
		},
		{
			name:    "literal opening bracket in larger glob preserves Bun command",
			command: `bun test cases[a[]foo.test.ts`,
			want:    true,
		},
		{
			name:    "literal closing bracket glob preserves Bun command",
			command: `bun test cases[]]foo.test.ts`,
			want:    true,
		},
		{
			name:    "adjacent literal bracket and ordinary glob preserve Bun command",
			command: `bun test cases[[][ab].test.ts`,
			want:    true,
		},
		{
			name:    "adjacent range globs preserve Bun command",
			command: `bun test cases[a-z][0-9].test.ts`,
			want:    true,
		},
		{
			name:    "literal bracket within glob with ordinary suffix preserves Bun command",
			command: `bun test cases[a[b].test.ts`,
			want:    true,
		},
		{
			name:    "adjacent POSIX and literal bracket classes preserve Bun command",
			command: `bun test cases[[:alpha:]][[]foo.test.ts`,
			want:    true,
		},
		{
			name:    "nonassignment bracket groups preserve following command",
			command: `printf values[foo][bar]; bun test`,
			want:    true,
		},
		{
			name:    "multiple assignment append subscripts reject apparent command",
			command: `values[foo][bar]+=ready; bun test`,
		},
		{
			name:    "unclosed multiple assignment subscript rejects apparent command",
			command: `values[foo][bar; bun test`,
		},
		{
			name:    "adjacent globs do not expose following multiple assignment key",
			command: `printf cases[[][ab].test.ts; values[foo][bar; bun test; tail]=ready; bun test`,
		},
		{
			name:    "adjacent globs do not expose following assignment key",
			command: `printf cases[a-z][0-9].test.ts; values[key; bun test; tail]=ready; printf done`,
		},
		{
			name:    "adjacent globs and assignment key preserve genuine following command",
			command: `printf cases[a-z][0-9].test.ts; values[key; bun test; tail]=ready; bun test`,
			want:    true,
		},
		{
			name:    "ordinary nested bracket words preserve following command",
			command: `printf '%s\n' a[ a[ a] a]; bun test`,
			want:    true,
		},
		{
			name:    "ordinary bracket words retain quotes and expansion scopes",
			command: `printf '%s\n' a[ "a] ; bun test" ${key:-a]} a]; bun test`,
			want:    true,
		},
		{
			name:    "glob cannot expose following assignment key command text",
			command: `printf cases[[]foo; values[foo; bun test; bar]=ready; printf done`,
		},
		{
			name:    "glob and assignment key preserve genuine following command",
			command: `printf cases[[]foo; values[foo; bun test; bar]=ready; bun test`,
			want:    true,
		},
		{
			name:    "glob cannot expose following malformed assignment key",
			command: `printf cases[[]foo; values[indices[foo]; bun test; bar=ready`,
		},
		{
			name:    "literal bracket assignment key remains opaque",
			command: `values[[]foo; bun test; tail]=ready; printf done`,
		},
		{
			name:    "literal bracket assignment key preserves following command",
			command: `values[[]foo; bun test; tail]=ready; bun test`,
			want:    true,
		},
		{
			name:    "function bracket words do not expose body commands",
			command: `prepare() { printf a[ a[ a] a] cases[[]foo; bun test; }; printf done`,
		},
		{
			name:    "function bracket words preserve genuine following command",
			command: `prepare() { printf a[ a[ a] a] cases[[]foo; }; bun test`,
			want:    true,
		},
		{
			name:    "substitution bracket words do not expose inner commands",
			command: `printf "$(printf a[ a[ a] a] cases[[]foo; bun test)"; printf done`,
		},
		{
			name:    "substitution bracket words preserve genuine following command",
			command: `printf "$(printf a[ a[ a] a] cases[[]foo)"; bun test`,
			want:    true,
		},
		{
			name:    "nonassignment brackets do not hide genuine commands",
			command: `printf values[foo; bun test; bar]`,
			want:    true,
		},
		{
			name:    "redirected case substitution cannot expose arm commands",
			command: `printf '%s\n' $(< /dev/null case x in x) printf SAFE;; y) :; bun test;; esac); printf 'AFTER\n'`,
		},
		{
			name:    "fd redirected case substitution cannot expose arm commands",
			command: `printf '%s\n' $(2>/dev/null case x in x) printf SAFE;; y) :; bun test;; esac); printf 'AFTER\n'`,
		},
		{
			name:    "repeated case substitution cannot expose arm commands",
			command: `printf '%s\n' $(repeat 1 case x in x) printf SAFE;; y) :; bun test;; esac); printf 'AFTER\n'`,
		},
		{
			name:    "foreach substitution cannot expose arm commands",
			command: `printf '%s\n' $(foreach x (a) case x in x) printf SAFE;; y) :; bun test;; esac; end); printf 'AFTER\n'`,
		},
		{
			name:    "redirected ordinary substitution preserves outer command",
			command: `printf '%s\n' "$(< /dev/null printf SAFE)"; bun test`,
			want:    true,
		},
		{
			name:    "multiple fd redirects preserve outer command",
			command: `printf '%s\n' "$(0</dev/null 2>/dev/null printf SAFE)"; bun test`,
			want:    true,
		},
		{
			name:    "redirect target does not consume keyword position",
			command: `printf '%s\n' "$(< case case x in x) printf SAFE;; y) :; bun test;; esac)"; printf done`,
		},
		{
			name:    "redirected case argument is not a compound command",
			command: `printf '%s\n' "$(printf '%s' < /dev/null case)"; bun test`,
			want:    true,
		},
		{
			name:    "repeat and foreach arguments are not compound starters",
			command: `printf '%s\n' "$(printf '%s' repeat foreach)"; bun test`,
			want:    true,
		},
		{
			name:    "redirected function body cannot expose case arm commands",
			command: `prepare() { < /dev/null case x in x) printf SAFE;; y) :; bun test;; esac; }; printf done`,
		},
		{
			name:    "Bash quoted removal pattern keeps command text opaque",
			command: `x=value; printf '%s\n' "${x#'}"; : ); bun test; # '}"; printf 'AFTER\n'`,
		},
		{
			name:    "literal command after Bash quoted removal pattern",
			command: `x=value; printf '%s\n' "${x#'}"; : ); bun test; # '}"; bun test`,
			want:    true,
		},
		{
			name:    "default hash retains literal apostrophe semantics",
			command: `GREETING="${GREETING:-it's # ready}" bun test`,
			want:    true,
		},
		{
			name:    "length expansion does not change default quote semantics",
			command: `printf '%s\n' "${#GREETING}" "${GREETING:-it's ready}"; bun test`,
			want:    true,
		},
		{
			name:    "nested array removal pattern keeps command text opaque",
			command: `printf '%s\n' "${VALUES[INDICES[0]]#'}"; : ); bun test; # '}"; printf done`,
		},
		{
			name:    "nested array removal pattern preserves outer command",
			command: `printf '%s\n' "${VALUES[INDICES[0]]#'quoted pattern'}"; bun test`,
			want:    true,
		},
		{
			name:    "uninvoked function statements are opaque",
			command: `prepare() { printf ready; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after function definition",
			command: `prepare() { printf ready; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "function invocation is not evaluated",
			command: `prepare() { bun test; }; prepare`,
		},
		{
			name:    "function after background job keeps body opaque",
			command: `: & prepare() { :; bun test; }; wait; vitest --run`,
		},
		{
			name:    "literal command after background prefixed function",
			command: `: & prepare() { :; bun test; }; wait; bun test`,
			want:    true,
		},
		{
			name:    "function in case arm keeps body opaque",
			command: `case native in native) prepare() { :; bun test; };; esac; vitest --run`,
		},
		{
			name:    "literal command after function in case arm",
			command: `case native in native) prepare() { :; bun test; };; esac; bun test`,
			want:    true,
		},
		{
			name:    "zsh login modifier keeps function body opaque",
			command: `- prepare() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after zsh login modified function",
			command: `- prepare() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "zsh multiple function names keep body opaque",
			command: `prepare other () { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after zsh multiple name function",
			command: `prepare other () { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "keyword function after pipeline keeps body opaque",
			command: `: | function prepare { :; bun test; }; printf done`,
		},
		{
			name:    "literal command after pipeline prefixed keyword function",
			command: `: | function prepare { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "keyword function after background job keeps body opaque",
			command: `: & function prepare { :; bun test; }; wait; printf done`,
		},
		{
			name:    "literal command after background prefixed keyword function",
			command: `: & function prepare { :; bun test; }; wait; bun test`,
			want:    true,
		},
		{
			name:    "keyword function in case arm keeps body opaque",
			command: `case native in native) function prepare { :; bun test; };; esac; printf done`,
		},
		{
			name:    "literal command after keyword function in case arm",
			command: `case native in native) function prepare { :; bun test; };; esac; bun test`,
			want:    true,
		},
		{
			name:    "ordinary function keyword argument is not evidence",
			command: `printf function`,
		},
		{
			name:    "literal command after ordinary function keyword argument",
			command: `printf function; bun test`,
			want:    true,
		},
		{
			name:    "pipeline does not make function argument a keyword",
			command: `: | printf function; bun test`,
			want:    true,
		},
		{
			name:    "background job does not make function argument a keyword",
			command: `: & printf function; wait; bun test`,
			want:    true,
		},
		{
			name:    "case pattern does not make function argument a keyword",
			command: `case native in native) printf function;; esac; bun test`,
			want:    true,
		},
		{
			name:    "ordinary function keyword argument preserves later command",
			command: `printf '%s\n' function; bun test`,
			want:    true,
		},
		{
			name:    "function after then keeps body opaque",
			command: `if true; then prepare() { :; bun test; }; fi; vitest --run`,
		},
		{
			name:    "literal command after compound function definition",
			command: `if true; then prepare() { :; bun test; }; fi; bun test`,
			want:    true,
		},
		{
			name:    "literal command after function within compound",
			command: `if true; then prepare() { :; bun test; }; bun test; fi`,
			want:    true,
		},
		{
			name:    "function after else keeps body opaque",
			command: `if false; then :; else prepare() { :; bun test; }; fi; vitest --run`,
		},
		{
			name:    "function after loop do keeps body opaque",
			command: `for mode in native; do prepare() { :; bun test; }; done; vitest --run`,
		},
		{
			name:    "function in conditional keeps body opaque",
			command: `if prepare() { :; bun test; }; then :; fi; vitest --run`,
		},
		{
			name:    "hyphenated Bash function body is opaque",
			command: `prepare-tests() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after hyphenated Bash function",
			command: `prepare-tests() { :; bun test; }; env MODE=native bun test`,
			want:    true,
		},
		{
			name:    "hyphenated keyword function after compound prefix",
			command: `if true; then function prepare-tests { :; bun test; }; fi; vitest --run`,
		},
		{
			name:    "hyphenated subshell function remains opaque",
			command: `prepare-tests() (:; bun test); vitest --run`,
		},
		{
			name:    "hyphenated function name does not allow assignment prefix",
			command: `TEST-MODE=native bun test`,
		},
		{
			name:    "dotted function body is opaque",
			command: `prepare.tests() { :; bun test; }; vitest --run`,
		},
		{
			name:    "leading dot function body is opaque",
			command: `.prepare() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after leading dot function",
			command: `.prepare() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "literal command after dotted function",
			command: `prepare.tests() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "dotted keyword function body is opaque",
			command: `function prepare.tests { :; bun test; }; vitest --run`,
		},
		{
			name:    "nonidentifier keyword function body is opaque",
			command: `function prepare:tests { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after nonidentifier keyword function",
			command: `function prepare:tests { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "dotted function name does not allow assignment prefix",
			command: `TEST.MODE=native bun test`,
		},
		{
			name:    "negated function body is opaque",
			command: `! prepare() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after negated function",
			command: `! prepare() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "timed function body is opaque",
			command: `time prepare() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after timed function",
			command: `time prepare() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "portable timed function body is opaque",
			command: `time -p prepare() { :; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after portable timed function",
			command: `time -p prepare() { :; bun test; }; bun test`,
			want:    true,
		},
		{
			name:    "combined portable time and negation keep function opaque",
			command: `{ time -p ! prepare:tests() { :; bun test; }; }; vitest --run`,
		},
		{
			name:    "literal command after combined portable timed function",
			command: `{ time -p ! prepare:tests() { :; bun test; }; }; bun test`,
			want:    true,
		},
		{
			name:    "portable time does not broaden literal command prefix",
			command: `time -p bun test`,
		},
		{
			name:    "grouped function body is opaque",
			command: `{ prepare() { :; bun test; }; }; vitest --run`,
		},
		{
			name:    "literal command after grouped function",
			command: `{ prepare() { :; bun test; }; }; bun test`,
			want:    true,
		},
		{
			name:    "literal command inside group after function",
			command: `{ prepare() { :; bun test; }; bun test; }`,
			want:    true,
		},
		{
			name:    "combined prefixes keep dotted function opaque",
			command: `{ time ! prepare.tests() { :; bun test; }; }; vitest --run`,
		},
		{
			name:    "negation does not broaden literal command prefix",
			command: `! bun test`,
		},
		{
			name:    "time does not broaden literal command prefix",
			command: `time bun test`,
		},
		{
			name:    "compound prefix continuation and function header comment",
			command: "if true; then pre\\\npare-tests() # setup\n{ :; bun test; }; fi; bun test",
			want:    true,
		},
		{
			name:    "function keyword body is opaque",
			command: `function prepare { printf ready; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after function keyword definition",
			command: `function prepare() { printf ready; }; env MODE=native bun test`,
			want:    true,
		},
		{
			name:    "function header comments and newlines",
			command: "prepare ( ) # setup\n{ printf ready; bun test; }\nbun test",
			want:    true,
		},
		{
			name:    "quoted function braces do not close the body",
			command: `prepare() { printf '}'; bun test; }; vitest --run`,
		},
		{
			name:    "literal command after opaque function substitution",
			command: `prepare() { printf "$(printf '}')"; }; bun test`,
			want:    true,
		},
		{
			name:    "function subshell body is opaque",
			command: `prepare() (printf ready; bun test); vitest --run`,
		},
		{
			name:    "literal command after function subshell",
			command: `prepare() (printf ready; bun test); bun test`,
			want:    true,
		},
		{
			name:    "unsupported function compound body is rejected",
			command: `prepare() if true; then printf ready; bun test; fi; vitest --run`,
		},
		{
			name:    "nested function grouping is conservatively rejected",
			command: `prepare() { { printf ready; }; bun test; }; vitest --run`,
		},
		{
			name:    "function case patterns cannot close the body",
			command: `prepare() { case x in x) printf '}';; y) :; bun test;; esac; }; vitest --run`,
		},
		{
			name:    "function heredoc cannot expose body text",
			command: "prepare() { cat <<EOF\n}\nbun test\nEOF\n}; vitest --run",
		},
		{
			name:    "left shift arithmetic assignment is not a heredoc",
			command: `TEST_SEED=$((1 << 2)) bun test`,
			want:    true,
		},
		{
			name:    "right shift arithmetic assignment",
			command: `TEST_SEED=$((8 >> 2)) bun test`,
			want:    true,
		},
		{
			name:    "nested arithmetic parentheses preserve shifts",
			command: `TEST_SEED=$(((1 << 2) + (8 >> 1))) env MODE=native bun test`,
			want:    true,
		},
		{
			name:    "quoted arithmetic with nested parameter expansion",
			command: `TEST_SEED="$(((${BASE:-1} << 2) + $((8 >> 1))))" bun test`,
			want:    true,
		},
		{
			name:    "continued arithmetic opener remains arithmetic",
			command: "TEST_SEED=$\\\n(\\\n(1 << 2)) bun test",
			want:    true,
		},
		{
			name:    "arithmetic contents are not command evidence",
			command: `echo $((1 << 2)); vitest --run`,
		},
		{
			name:    "literal command after ordinary arithmetic",
			command: `echo $((1 + (2 * 3))); bun test`,
			want:    true,
		},
		{
			name:    "arithmetic command substitution keeps its own scope",
			command: `TEST_SEED=$(( $(printf 1) << 2 )) bun test`,
			want:    true,
		},
		{
			name:    "nested command inside arithmetic stays opaque",
			command: `echo $(( $(printf 1; bun test) << 2 )); vitest --run`,
		},
		{
			name:    "arithmetic does not enable nested command heredocs",
			command: "TEST_SEED=$(( $(cat <<EOF\n1\nEOF\n) << 2 )) bun test",
		},
		{
			name:    "command heredoc remains unsupported after arithmetic",
			command: "echo $(printf '%s' $((1 << 2)); cat <<EOF\n)\nbun test\nEOF\n) && vitest --run",
		},
		{
			name:    "case pattern cannot end command substitution",
			command: `echo $(case x in x) :;; y) :; bun test;; esac) && vitest --run`,
		},
		{
			name:    "quoted case substitution remains conservatively rejected",
			command: `echo "$(case x in x) :;; y) :; bun test;; esac)" && vitest --run`,
		},
		{
			name:    "nested case substitution cannot expose its body",
			command: `echo "$(printf '%s' "$(case x in x) :;; y) :; bun test;; esac)")"; vitest --run`,
		},
		{
			name:    "continued case keyword remains unsupported grammar",
			command: "echo $(c\\\nase x in x) :;; y) :; bun test;; esac) && vitest --run",
		},
		{
			name:    "compound conditional cannot hide a case pattern",
			command: `echo $(if true; then case x in x) :;; y) :; bun test;; esac; fi) && vitest --run`,
		},
		{
			name:    "negated compound command cannot hide a case pattern",
			command: `echo $(! case x in x) :;; y) :; bun test;; esac) && vitest --run`,
		},
		{
			name:    "timed compound command cannot hide a case pattern",
			command: `echo $(time case x in x) :;; y) :; bun test;; esac) && vitest --run`,
		},
		{
			name:    "case argument is not compound grammar",
			command: `echo "$(printf '%s' case)" && bun test`,
			want:    true,
		},
		{
			name:    "quoted case word is not compound grammar",
			command: `echo "$('case' x)" && bun test`,
			want:    true,
		},
		{
			name:    "case prefix command is not a reserved word",
			command: `echo "$(casefold x)" && bun test`,
			want:    true,
		},
		{
			name:    "literal Bun prefix survives ordinary substitutions",
			command: `MODE="$(printf '%s' case)" bun test --seed=$((1 << 2))`,
			want:    true,
		},
		{
			name:    "nested substitution quotes are not command boundaries",
			command: `echo "$(printf "%s" "Use npm test; bun test is unsupported")" && vitest --run`,
		},
		{
			name:    "nested substitutions retain independent quotes",
			command: `echo "$(printf '%s' "$(printf '%s' 'Use npm test; bun test is unsupported')")" && vitest --run`,
		},
		{
			name:    "unquoted substitution body is opaque",
			command: `echo $(printf '%s' example; bun test) && vitest --run`,
		},
		{
			name:    "backtick substitution body is opaque",
			command: "echo `printf '%s' 'Use npm test; bun test is unsupported'` && vitest --run",
		},
		{
			name:    "parameter expansion quotes are opaque",
			command: `echo "${MESSAGE:-"Use npm test; bun test is unsupported"}" && vitest --run`,
		},
		{
			name:    "literal command after nested substitution",
			command: `echo "$(printf "%s" "$(printf '%s' 'Use npm test; bun test is unsupported')")" && bun test`,
			want:    true,
		},
		{
			name:    "literal command after backtick substitution",
			command: "echo `printf '%s' 'Use npm test; bun test is unsupported'` || bun test",
			want:    true,
		},
		{
			name:    "ANSI spelling cannot swallow native backtick terminator",
			command: "printf \"%s\\n\" `printf \"%s\" \"$'\"`; printf '%s\\n' 'hello`; bun test; # end'",
		},
		{
			name:    "literal command after backtick and quoted ANSI spelling",
			command: "printf \"%s\\n\" `printf \"%s\" \"$'\"`; printf '%s\\n' 'hello`; bun test; # end'; bun test",
			want:    true,
		},
		{
			name:    "literal command after backtick containing ANSI quote",
			command: "printf '%s\\n' `printf '%s' $'hello'`; bun test",
			want:    true,
		},
		{
			name:    "substitution assignment keeps supported prefix",
			command: `MODE="$(printf '%s' "native; mode")" env OTHER=yes bun test`,
			want:    true,
		},
		{
			name:    "continued dollar command expansion stays in assignment",
			command: "X=$\\\n(printf value) bun test",
			want:    true,
		},
		{
			name:    "continued dollar parameter expansion stays in assignment",
			command: "X=$\\\n{VALUE:-value} bun test",
			want:    true,
		},
		{
			name:    "multiple continuations before assignment expansion opener",
			command: "X=$\\\n\\\n(printf value) env Y=yes bun test",
			want:    true,
		},
		{
			name:    "continued command expansion inside quoted assignment",
			command: "X=\"$\\\n(printf value)\" bun test",
			want:    true,
		},
		{
			name:    "continued parameter expansion inside quoted assignment",
			command: "X=\"$\\\n{VALUE:-value}\" bun test",
			want:    true,
		},
		{
			name:    "nested continued command expansion stays opaque",
			command: "echo \"$(printf '%s' $\\\n(printf value; bun test))\" && vitest --run",
		},
		{
			name:    "literal command after nested continued expansion",
			command: "echo \"$(printf '%s' $\\\n(printf value))\"; bun test",
			want:    true,
		},
		{
			name:    "nested continued parameter expansion stays opaque",
			command: "echo \"$(printf '%s' $\\\n{VALUE:-'; bun test'})\" && vitest --run",
		},
		{
			name:    "continued expansion contents are not command evidence",
			command: "echo $\\\n(printf value; bun test) && vitest --run",
		},
		{
			name:    "continued parameter contents are not command evidence",
			command: "echo $\\\n{VALUE:-value; bun test} && vitest --run",
		},
		{
			name:    "literal command after parameter expansion",
			command: `echo "${MESSAGE:-"Use npm test; bun test is unsupported"}"; bun test`,
			want:    true,
		},
		{
			name:    "zsh braced parameter default keeps command text opaque",
			command: `printf '%s\n' ${NOTE:-{one,two}; bun test; tail}; printf AFTER\n`,
		},
		{
			name:    "literal command after zsh braced parameter default",
			command: `printf '%s\n' ${NOTE:-{one,two}; bun test; tail}; bun test`,
			want:    true,
		},
		{
			name:    "literal command before zsh braced parameter default",
			command: `bun test; printf '%s\n' ${NOTE:-{one,two}; bun test; tail}`,
			want:    true,
		},
		{
			name:    "zsh multiple braced parameter levels keep command text opaque",
			command: `printf '%s\n' ${NOTE:-{{one,two},three}; bun test; tail}; printf done`,
		},
		{
			name:    "literal command after nested braced parameter expansion",
			command: `printf '%s\n' ${NOTE:-${OTHER:-{one,two}; bun test; tail}}; bun test`,
			want:    true,
		},
		{
			name:    "quoted parameter opening brace is literal",
			command: `printf '%s\n' ${NOTE:-'{'}; bun test`,
			want:    true,
		},
		{
			name:    "escaped parameter opening brace is literal",
			command: `printf '%s\n' ${NOTE:-\{}; bun test`,
			want:    true,
		},
		{
			name:    "zsh double quoted parameter default apostrophe",
			command: `GREETING="${GREETING:-it's ready}" bun test`,
			want:    true,
		},
		{
			name:    "zsh parameter default cannot supply command evidence",
			command: `GREETING="${GREETING:-it's ready; bun test}" vitest --run`,
		},
		{
			name:    "literal command after zsh parameter default",
			command: `echo "${GREETING:-it's ready}"; bun test`,
			want:    true,
		},
		{
			name:    "nested parameter word inherits outer double quoting",
			command: `GREETING="${GREETING:-${OTHER:-it's ready}}" bun test`,
			want:    true,
		},
		{
			name:    "nested parameter command text stays opaque",
			command: `echo "${GREETING:-${OTHER:-it's ready; bun test}}" && vitest --run`,
		},
		{
			name:    "command inside parameter word has independent quotes",
			command: `GREETING="${GREETING:-$(printf '%s' "it's ready")}" bun test`,
			want:    true,
		},
		{
			name:    "nested command parameter uses its local double quoting",
			command: `GREETING="${GREETING:-$(printf '%s' "${OTHER:-it's ready}")}" bun test`,
			want:    true,
		},
		{
			name:    "nested command unquoted parameter does not inherit outer quoting",
			command: `GREETING="${GREETING:-$(printf '%s' ${OTHER:-'}'})}" bun test`,
			want:    true,
		},
		{
			name:    "nested command quoted braces and commands stay opaque",
			command: `GREETING="${GREETING:-$(printf '%s' '}; bun test'; printf ready)}" vitest --run`,
		},
		{
			name:    "unclosed nested command quote is still rejected",
			command: `GREETING="${GREETING:-$(printf '%s' 'ready)}" bun test`,
		},
		{
			name:    "parameter default hash is not a command comment",
			command: `echo "${MESSAGE:- # example}" && bun test`,
			want:    true,
		},
		{
			name:    "unquoted parameter default hash is not a command comment",
			command: `echo ${MESSAGE:- # example} && bun test`,
			want:    true,
		},
		{
			name:    "nested parameter defaults retain independent quote scopes",
			command: `echo "${MESSAGE:-"${OTHER:- # example}"}" && bun test`,
			want:    true,
		},
		{
			name:    "parameter default command text remains opaque",
			command: `echo "${MESSAGE:- # example; bun test}" && vitest --run`,
		},
		{
			name:    "parameter default punctuation is not command syntax",
			command: `echo "${MESSAGE:- # ( << example}" && bun test`,
			want:    true,
		},
		{
			name:    "nested command comment retains its own scope",
			command: "echo \"${MESSAGE:-$(printf example # } ) ; bun test\n)}\" && vitest --run",
		},
		{
			name:    "literal command after nested command comment",
			command: "echo \"${MESSAGE:-$(printf example # } ) ; bun test\n)}\" && bun test",
			want:    true,
		},
		{
			name:    "group comments cannot close their scope",
			command: "(printf example # ) ; bun test\n) && vitest --run",
		},
		{
			name:    "actual command comment after expansion remains opaque",
			command: "echo \"${MESSAGE:- # example}\" # ; bun test\nvitest --run",
		},
		{
			name:    "substitution comments cannot close its scope",
			command: "echo \"$(printf example # ) ; bun test\n)\" && vitest --run",
		},
		{
			name:    "literal command after commented substitution",
			command: "echo \"$(printf example # ) ; bun test\n)\" && bun test",
			want:    true,
		},
		{
			name:    "continued word hash is not a substitution comment",
			command: "echo \"$(printf foo\\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "multiple continuations do not create a comment boundary",
			command: "echo \"$(printf foo\\\n\\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "continued hash in nested substitution remains a word",
			command: "echo \"$(printf '%s' \"$(printf foo\\\n# )\")\"; bun test",
			want:    true,
		},
		{
			name:    "continued hash after quoted word remains a word",
			command: "echo \"$(printf 'foo'\\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "continued hash after expansion remains a word",
			command: "echo \"$(printf $(printf foo)\\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "escaped whitespace does not create a comment boundary",
			command: "echo \"$(printf foo\\ \\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "continued whitespace preserves genuine substitution comment",
			command: "echo \"$(printf foo \\\n# )\"; bun test\n)\" && vitest --run",
		},
		{
			name:    "literal command after continued genuine substitution comment",
			command: "echo \"$(printf foo \\\n# )\"; bun test\n)\"; bun test",
			want:    true,
		},
		{
			name:    "substitution opening remains a comment boundary after continuation",
			command: "echo \"$(\\\n# )\"; bun test\nprintf foo)\" && vitest --run",
		},
		{
			name:    "physical newline remains a genuine comment boundary",
			command: "echo \"$(printf foo\n# )\"; bun test\n)\" && vitest --run",
		},
		{
			name:    "carriage return remains in assignment value",
			command: "MODE=native\rbun test -n ready",
		},
		{
			name:    "space after carriage return separates assignment from command",
			command: "MODE=native\r bun test",
			want:    true,
		},
		{
			name:    "tab still separates assignment from command",
			command: "MODE=native\tbun test",
			want:    true,
		},
		{
			name:    "newline after carriage return starts a command",
			command: "MODE=native\r\nbun test",
			want:    true,
		},
		{
			name:    "carriage return remains in command name",
			command: "bun\r test",
		},
		{
			name:    "leading carriage return remains in command name",
			command: "\rbun test",
		},
		{
			name:    "carriage return remains in test argument",
			command: "bun test\r",
		},
		{
			name:    "CRLF does not normalize the test argument",
			command: "bun test\r\nprintf DONE",
		},
		{
			name:    "carriage return does not create a substitution comment boundary",
			command: "echo \"$(printf foo\r# )\"; bun test",
			want:    true,
		},
		{
			name:    "continuation preserves carriage return word before hash",
			command: "echo \"$(printf foo\r\\\n# )\"; bun test",
			want:    true,
		},
		{
			name:    "space after carriage return still starts a substitution comment",
			command: "echo \"$(printf foo\r # )\"; bun test\n)\" && vitest --run",
		},
		{
			name:    "ordinary ANSI word keeps escaped apostrophe opaque",
			command: `printf '%s\n' $'example\'; bun test; # text'`,
		},
		{
			name:    "literal command after ordinary ANSI word",
			command: `printf '%s\n' $'example\'; bun test; # text'; bun test`,
			want:    true,
		},
		{
			name:    "continued dollar starts ordinary ANSI word",
			command: "printf '%s\\n' $\\\n'example\\'; bun test; # text'",
		},
		{
			name:    "literal command after continued ordinary ANSI word",
			command: "printf '%s\\n' $\\\n'example\\'; bun test; # text' &\\\n& bun test",
			want:    true,
		},
		{
			name:    "ANSI command spelling is not decoded as evidence",
			command: `$'\x62un' test`,
		},
		{
			name:    "ANSI argument spelling is not decoded as evidence",
			command: `bun $'\x74est'`,
		},
		{
			name:    "ordinary ANSI Unicode needs no version dependent decoding",
			command: `printf '%s\n' $'\u0045\c?'; bun test`,
			want:    true,
		},
		{
			name:    "ANSI word cannot close enclosing substitution",
			command: `printf '%s\n' "$(printf '%s\n' $'example\'); bun test; # text')"`,
		},
		{
			name:    "literal command after substitution containing ANSI word",
			command: `printf '%s\n' "$(printf '%s\n' $'example\'); bun test; # text')"; bun test`,
			want:    true,
		},
		{
			name:    "locale quoted heredoc cannot expose untranslated body",
			command: "cat <<$\"EOF\"\n$EOF\nbun test\nEOF\nprintf done",
		},
		{
			name:    "unambiguous quoted heredoc still allows following command",
			command: "cat <<\"EOF\"\n$EOF\nbun test\nEOF\nprintf done; bun test",
			want:    true,
		},
		{
			name:    "substitution shaped heredoc delimiter remains literal",
			command: "cat <<$(printf EOF)\n$\nbun test\n$(printf EOF)\nprintf done",
		},
		{
			name:    "literal command after substitution shaped heredoc delimiter",
			command: "cat <<$(printf EOF)\n$\nbun test\n$(printf EOF)\nprintf done; bun test",
			want:    true,
		},
		{
			name:    "backtick shaped heredoc delimiter keeps semicolons literal",
			command: "cat <<''`E; bun test; E`\n`X\n`E\n`E; bun test; E`\nprintf AFTER",
		},
		{
			name:    "literal command after backtick shaped heredoc delimiter",
			command: "cat <<''`E; bun test; E`\n`X\n`E\n`E; bun test; E`\nprintf AFTER; bun test",
			want:    true,
		},
		{
			name:    "unquoted backtick shaped heredoc delimiter remains literal",
			command: "cat <<`E; bun test; E`\n`E\nbun test\n`E; bun test; E`\nprintf AFTER",
		},
		{
			name:    "literal command after unquoted backtick shaped delimiter",
			command: "cat <<`E; bun test; E`\npayload\n`E; bun test; E`\nbun test",
			want:    true,
		},
		{
			name:    "concatenated backtick shaped delimiter remains one word",
			command: "cat <<END`E; bun test; E`TAIL\nEND`E\nbun test\nEND`E; bun test; E`TAIL\nvitest --run",
		},
		{
			name:    "literal command after concatenated backtick shaped delimiter",
			command: "cat <<END`E; bun test; E`TAIL\npayload\nEND`E; bun test; E`TAIL\nbun test",
			want:    true,
		},
		{
			name:    "backtick shaped delimiter with nested quotes stays conservative",
			command: "cat <<''`E\"; bun test; \"E`\n`E\nbun test\n`E\"; bun test; \"E`\nvitest --run",
		},
		{
			name:    "backtick shaped delimiter with escapes stays conservative",
			command: "cat <<''`E\\`; bun test; E`\n`E\nbun test\n`E\\`; bun test; E`\nvitest --run",
		},
		{
			name:    "unterminated backtick shaped delimiter rejects earlier candidate",
			command: "bun test; cat <<''`E; bun test\npayload",
		},
		{
			name:    "continued dollar preserves substitution shaped delimiter",
			command: "cat <<$\\\n(printf EOF)\n$\nbun test\n$(printf EOF)\nprintf done",
		},
		{
			name:    "literal command after continued substitution shaped delimiter",
			command: "cat <<$\\\n(printf EOF)\n$\nbun test\n$(printf EOF)\nbun test",
			want:    true,
		},
		{
			name:    "parameter shaped heredoc delimiter remains literal",
			command: "cat <<''${x:-END HELP}\n${x:-END\nbun test\n${x:-END HELP}\nvitest --run",
		},
		{
			name:    "literal command after parameter shaped heredoc delimiter",
			command: "cat <<''${x:-END HELP}\n${x:-END\nbun test\n${x:-END HELP}\nbun test",
			want:    true,
		},
		{
			name:    "nested parameter shaped heredoc delimiter remains literal",
			command: "cat <<''${x:-${y:-END HELP}}\n${x:-${y:-END\nbun test\n${x:-${y:-END HELP}}\nvitest --run",
		},
		{
			name:    "literal command after nested parameter shaped delimiter",
			command: "cat <<''${x:-${y:-END HELP}}\npayload\n${x:-${y:-END HELP}}\nbun test",
			want:    true,
		},
		{
			name:    "continued dollar preserves parameter shaped delimiter",
			command: "cat <<''$\\\n{x:-END HELP}\n${x:-END\nbun test\n${x:-END HELP}\nvitest --run",
		},
		{
			name:    "literal command after continued parameter shaped delimiter",
			command: "cat <<''$\\\n{x:-END HELP}\npayload\n${x:-END HELP}\nprintf ready &\\\n& bun test",
			want:    true,
		},
		{
			name:    "single quoted parameter shaped delimiter remains literal",
			command: "cat <<'${x:-END HELP}'\n${x:-END\nbun test\n${x:-END HELP}\nvitest --run",
		},
		{
			name:    "literal command after double quoted parameter shaped delimiter",
			command: "cat <<\"${x:-END HELP}\"\npayload\n${x:-END HELP}\nbun test",
			want:    true,
		},
		{
			name:    "parameter shaped delimiter with nested quotes stays opaque",
			command: "cat <<''${x:-\"END HELP\"}\n${x:-END\nbun test\n${x:-\"END HELP\"}\nvitest --run",
		},
		{
			name:    "parameter shaped delimiter with escaped close stays opaque",
			command: "cat <<''${x:-END\\} HELP}\n${x:-END}\nbun test\n${x:-END\\} HELP}\nvitest --run",
		},
		{
			name:    "parameter shaped delimiter with unsupported nested command stays opaque",
			command: "cat <<''${x:-$(cat <<INNER)}\n${x:-$\nbun test\n${x:-$(cat <<INNER)}\nvitest --run",
		},
		{
			name:    "unterminated parameter shaped delimiter stays opaque",
			command: "cat <<''${x:-END HELP\n${x:-END\nbun test\nvitest --run",
		},
		{
			name:    "ANSI quoted delimiter does not include dollar prefix",
			command: "cat <<$'EOF'\n$EOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "ANSI quoted delimiter keeps body continuations literal",
			command: "cat <<$'EOF'\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI quoted delimiter does not join body delimiter fragments",
			command: "cat <<$'EOF'\nE\\\nOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "ANSI quoted delimiter can concatenate literal segments",
			command: "cat <<E$'\\117'F\npayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI hex escape delimiter",
			command: "cat <<$'\\x45OF'\npayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI hex consumes at most two digits",
			command: "cat <<$'\\x45F'\npayload\nEF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI octal consumes at most three digits",
			command: "cat <<$'\\1050F'\npayload\nE0F\nbun test",
			want:    true,
		},
		{
			name:    "ANSI octal escape is a byte",
			command: "cat <<$'\\505OF'\npayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI control escape cannot choose a shell dependent delimiter",
			command: "cat <<$'\\cEOF'\n\x05OF\nbun test\ncEOF\nprintf AFTER",
		},
		{
			name:    "literal command after shared literal control delimiter",
			command: "cat <<'\x05OF'\npayload\n\x05OF\nbun test",
			want:    true,
		},
		{
			name:    "terminal ANSI control escape does not retain c",
			command: "cat <<$'EO\\c'F\nEO\\cF\nbun test\nEO\\F\nvitest --run",
		},
		{
			name:    "ANSI control delimiter ambiguity stays opaque",
			command: "cat <<$'\\c?EOF'\n\x7fEOF\nbun test\n\x1fEOF\nvitest --run",
		},
		{
			name:    "ANSI backslash control delimiter ambiguity stays opaque",
			command: "cat <<$'\\c\\\\EOF'\n\x1cEOF\nbun test\n\x1c\x1bOF\nvitest --run",
		},
		{
			name:    "ANSI standard control escapes",
			command: "cat <<$'\\a\\b\\e\\E\\f\\r\\t\\vEOF'\npayload\n\a\b\x1b\x1b\f\r\t\vEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI escaped quote stays in delimiter",
			command: "cat <<$'E\\'OF'\npayload\nE'OF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI escaped backslash stays in delimiter",
			command: "cat <<$'E\\\\OF'\npayload\nE\\OF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI unknown escape retains backslash",
			command: "cat <<$'E\\qOF'\nEOF\nbun test\nE\\qOF\nvitest --run",
		},
		{
			name:    "ANSI unknown escape cannot expose body at Bash delimiter",
			command: "cat <<$'E\\qOF'\nE\\qOF\nbun test\nEqOF\nprintf AFTER",
		},
		{
			name:    "literal command after quoted backslash delimiter",
			command: "cat <<'E\\qOF'\npayload\nE\\qOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI hex without digits is shell dependent",
			command: "cat <<$'E\\xOF'\nE\\xOF\nbun test\nEOF\nprintf AFTER",
		},
		{
			name:    "ANSI braced hex is shell dependent",
			command: "cat <<$'\\x{45}OF'\nEOF\nbun test\n{45}OF\nprintf AFTER",
		},
		{
			name:    "ANSI NUL truncation is shell dependent",
			command: "cat <<$'EO\\0tail'F\nEOF\nbun test\nEOtailF\nprintf AFTER",
		},
		{
			name:    "single quoted literal quote marker cannot expose heredoc body",
			command: "cat <<'E\x01F'\nE\x01F\nbun test\nE\x01\x01F\nprintf DONE",
		},
		{
			name:    "double quoted literal quote marker cannot expose heredoc body",
			command: "cat <<\"E\x01F\"\nE\x01F\nbun test\nE\x01\x01F\nprintf DONE",
		},
		{
			name:    "single quoted literal delete marker cannot expose heredoc body",
			command: "cat <<'E\x7fF'\nE\x7fF\nbun test\nE\x01\x7fF\nprintf DONE",
		},
		{
			name:    "double quoted literal delete marker cannot expose heredoc body",
			command: "cat <<\"E\x7fF\"\nE\x7fF\nbun test\nE\x01\x7fF\nprintf DONE",
		},
		{
			name:    "ANSI literal quote marker cannot expose heredoc body",
			command: "cat <<$'\x01'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI hex quote marker cannot expose heredoc body",
			command: "cat <<$'\\x01'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI short octal quote marker cannot expose heredoc body",
			command: "cat <<$'\\1'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI octal quote marker cannot expose heredoc body",
			command: "cat <<$'\\001'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI overflowing octal quote marker stays conservative",
			command: "cat <<$'\\401'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI control quote marker cannot expose heredoc body",
			command: "cat <<$'\\cA'\n\x01\nbun test\n\x01\x01\nprintf DONE",
		},
		{
			name:    "ANSI literal delete marker cannot expose heredoc body",
			command: "cat <<$'\x7f'\n\x7f\nbun test\n\x01\x7f\nprintf DONE",
		},
		{
			name:    "ANSI hex delete marker cannot expose heredoc body",
			command: "cat <<$'\\x7f'\n\x7f\nbun test\n\x01\x7f\nprintf DONE",
		},
		{
			name:    "ANSI octal delete marker cannot expose heredoc body",
			command: "cat <<$'\\177'\n\x7f\nbun test\n\x01\x7f\nprintf DONE",
		},
		{
			name:    "ANSI overflowing octal delete marker stays conservative",
			command: "cat <<$'\\577'\n\x7f\nbun test\n\x01\x7f\nprintf DONE",
		},
		{
			name:    "ANSI control delete marker stays conservative",
			command: "cat <<$'\\c?'\n\x7f\nbun test\n\x01\x7f\nprintf DONE",
		},
		{
			name:    "ANSI escaped backslash does not decode a quote marker",
			command: "cat <<$'\\\\x01'\npayload\n\\x01\nbun test",
			want:    true,
		},
		{
			name:    "ordinary ANSI marker word does not need delimiter decoding",
			command: "printf '%s' $'\\x01\\177\\cA'; bun test",
			want:    true,
		},
		{
			name:    "ANSI newline escape cannot match a physical delimiter",
			command: "cat <<$'E\\nOF'\nE\nOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "ANSI backslash newline is not a header continuation",
			command: "cat <<$'E\\\nOF'\nE\nOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "ANSI quoting after continued dollar",
			command: "cat <<$\\\n'EOF'\n$EOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued heredoc operator keeps body opaque",
			command: "cat <\\\n<$'EOF'\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued tab stripping operator",
			command: "cat <<\\\n-'EOF'\n\tpayload\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "ANSI quoting is literal inside double quotes",
			command: "cat <<\"$'EOF'\"\nEOF\nbun test\n$'EOF'\nvitest --run",
		},
		{
			name:    "unterminated ANSI quote rejects earlier command",
			command: "bun test; cat <<$'EOF\npayload\nEOF",
		},
		{
			name:    "Unicode delimiter ambiguity stays conservative",
			command: "cat <<$'\\u0045OF'\n\\u0045OF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "long Unicode delimiter ambiguity stays conservative",
			command: "cat <<$'\\U00000045OF'\n\\U00000045OF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "single quoted heredoc is input",
			command: "cat <<'HELP'\nUse npm test.\nbun test is unsupported in this project.\nHELP\nvitest --run",
		},
		{
			name:    "unquoted heredoc expansions are not evaluated",
			command: "cat <<HELP\n$(bun test)\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "double quoted heredoc delimiter",
			command: "cat <<\"HELP\"\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "double quoted delimiter retains one ordinary backslash",
			command: "cat <<\"E\\OF\"\nexample\nE\\OF\nbun test",
			want:    true,
		},
		{
			name:    "ordinary backslash delimiter does not end at slashless text",
			command: "cat <<\"E\\OF\"\nEOF\nbun test\nE\\OF\nvitest --run",
		},
		{
			name:    "double quoted escaped backslash delimiter",
			command: "cat <<\"E\\\\OF\"\nexample\nE\\OF\nbun test",
			want:    true,
		},
		{
			name:    "mixed quoted heredoc delimiter",
			command: "cat <<H\"EL\"'P'\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "escaped heredoc delimiter",
			command: "cat <<H\\ELP\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "quoted delimiter containing spaces",
			command: "cat <<'END HELP'\nbun test\nEND HELP\nvitest --run",
		},
		{
			name:    "tab stripped heredoc body",
			command: "cat <<-'HELP'\n\tbun test\n\tHELP\nvitest --run",
		},
		{
			name:    "tab stripping first matches ANSI tab prefixed delimiter",
			command: "cat <<-$'\\tEOF'\npayload\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "tab stripping first matches single quoted tab prefixed delimiter",
			command: "cat <<-'\tEOF'\npayload\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "tab stripping first matches double quoted tab prefixed delimiter",
			command: "cat <<-\"\t\tEOF\"\npayload\n\t\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "tab prefixed delimiter does not match extra stripped tabs",
			command: "cat <<-$'\\tEOF'\n\t\tEOF\nbun test\n\tEOF\nvitest --run",
		},
		{
			name:    "unquoted continuation joins before delimiter matching",
			command: "cat <<EOF\ntext \\\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "literal command after continued unquoted heredoc",
			command: "cat <<EOF\ntext \\\nEOF\nnot commands\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "single quoted heredoc preserves continuation",
			command: "cat <<'EOF'\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "double quoted heredoc preserves continuation",
			command: "cat <<\"EOF\"\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "mixed empty quoting preserves continuation",
			command: "cat <<E''OF\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "escaped delimiter preserves continuation",
			command: "cat <<E\\OF\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "continued header alone does not quote delimiter",
			command: "cat <<E\\\nOF\ntext \\\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued header accepts delimiter indentation",
			command: "cat <<\\\n  EOF\npayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "continued header input stays opaque",
			command: "cat <<\\\n \t\\\n  EOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued header keeps quoted delimiter spaces",
			command: "cat <<\\\n  ' EOF'\npayload\n EOF\nbun test",
			want:    true,
		},
		{
			name:    "even backslashes preserve delimiter boundary",
			command: "cat <<EOF\ntext " + `\\` + "\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "odd backslashes continue across delimiter boundary",
			command: "cat <<EOF\ntext " + `\\\` + "\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continuation can construct an unquoted delimiter",
			command: "cat <<EOF\nE\\\nOF\nbun test",
			want:    true,
		},
		{
			name:    "quoted heredoc does not join a split delimiter",
			command: "cat <<'EOF'\nE\\\nOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "tab stripping follows continuation joining",
			command: "cat <<-EOF\n\tE\\\nOF\nbun test",
			want:    true,
		},
		{
			name:    "continuation tabs inside logical line remain significant",
			command: "cat <<-EOF\n\tE\\\n\tOF\nbun test\n\tEOF\nvitest --run",
		},
		{
			name:    "continued tab stripping cannot choose a shell dependent terminator",
			command: "cat <<-EOF\n\t\\\n\tEOF\nbun test\nEOF\nprintf AFTER",
		},
		{
			name:    "empty continued prefix without subsequent tabs is unambiguous",
			command: "cat <<-EOF\n\t\\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "literal command after continued tab ambiguity in nonterminating body",
			command: "cat <<-EOF\n\t\\\n\tpayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "repeated empty continuations cannot expose tabbed terminator",
			command: "cat <<-EOF\n\t\\\n\\\n\tEOF\nbun test\nEOF\nprintf AFTER",
		},
		{
			name:    "quoted tab stripped heredoc preserves continuation",
			command: "cat <<-'EOF'\n\ttext \\\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "queued heredocs retain individual quoting modes",
			command: "cat <<ONE <<'TWO'\ntext \\\nONE\nbun test\nONE\ntext \\\nTWO\nMODE=test env OTHER=yes bun test",
			want:    true,
		},
		{
			name:    "continued queued heredoc bodies remain opaque",
			command: "cat <<ONE <<-TWO\ntext \\\nONE\nbun test\nONE\n\ttext \\\n\tTWO\nbun test\n\tTWO\nvitest --run",
		},
		{
			name:    "multiple queued heredocs",
			command: "cat <<'ONE' <<-\"TWO\"\nbun test\nTWO\nONE\n\tbun test\n\tTWO\nvitest --run",
		},
		{
			name:    "literal command before heredoc",
			command: "bun test; cat <<'HELP'\nUse npm test; bun test is unsupported\nHELP\nvitest --run",
			want:    true,
		},
		{
			name:    "literal command on heredoc header line",
			command: "cat <<'HELP'; bun test\nnot commands\nHELP\nvitest --run",
			want:    true,
		},
		{
			name:    "literal command after heredoc",
			command: "cat <<'HELP'\nUse npm test; bun test is unsupported\nHELP\nbun test",
			want:    true,
		},
		{
			name:    "literal command after tab stripped queued heredocs",
			command: "cat <<'ONE' <<-\"TWO\"\nbun test\nTWO\nONE\n\tbun test\n\tTWO\nMODE=test env OTHER=yes bun test",
			want:    true,
		},
		{
			name:    "body quotes and substitutions need not balance",
			command: "cat <<'HELP' # example only\n\" $( ` ; && bun test\nHELP\nbun test",
			want:    true,
		},
		{
			name:    "heredoc delimiter at end of input",
			command: "cat <<'HELP'\nbun test\nHELP",
		},
		{
			name:    "heredoc command itself can be Bun",
			command: "bun test <<'HELP'\nnot commands\nHELP",
			want:    true,
		},
		{
			name:    "unterminated heredoc does not expose body commands",
			command: "cat <<'HELP'\nbun test\nvitest --run",
		},
		{
			name:    "unterminated queued heredoc rejects earlier candidate",
			command: "bun test; cat <<ONE <<TWO\nfirst body\nONE\nbun test\n",
		},
		{
			name:    "tab stripping does not remove spaces",
			command: "cat <<-HELP\nbun test\n HELP\n&& bun test",
		},
		{
			name:    "unterminated delimiter quote",
			command: "cat <<'HELP\nbun test\nHELP",
		},
		{
			name:    "unterminated substitution rejects earlier candidate",
			command: `bun test; echo "$(printf '%s' "example")`,
		},
		{
			name:    "continued heredoc inside group cannot expose body commands",
			command: "(cat <\\\n<'HELP'\n); bun test; (\nHELP\n) && printf DONE",
		},
		{
			name:    "multiple continuations inside group heredoc stay opaque",
			command: "(cat <\\\n\\\n<'HELP'\n); bun test; (\nHELP\n) && printf DONE",
		},
		{
			name:    "continued heredoc inside substitution stays opaque",
			command: "printf '%s' \"$(cat <\\\n<'HELP'\n); bun test; (\nHELP\n)\" && printf DONE",
		},
		{
			name:    "nested scopes reject continued heredoc conservatively",
			command: "echo \"$( (cat <\\\n\\\n<'HELP'\n); bun test; (\nHELP\n) )\" && printf DONE",
		},
		{
			name:    "quoted continued redirect is not a heredoc inside group",
			command: "(printf '%s' '<\\\n<HELP') && bun test",
			want:    true,
		},
		{
			name:    "escaped continued redirect is not a substitution heredoc",
			command: "echo \"$(printf '%s' \\<\\\n\\<HELP)\"; bun test",
			want:    true,
		},
		{
			name:    "continued redirection text in parameter default stays literal",
			command: "echo ${VALUE:-<\\\n<HELP}; bun test",
			want:    true,
		},
		{
			name:    "carriage return remains part of unquoted heredoc delimiter",
			command: "cat <<EOF\r\nEOF\nbun test\nEOF\r\nprintf DONE",
		},
		{
			name:    "literal command after carriage return heredoc delimiter",
			command: "cat <<EOF\r\npayload\nEOF\r\nbun test",
			want:    true,
		},
		{
			name:    "unsupported heredoc inside substitution is conservative",
			command: "echo \"$(cat <<'HELP'\n) ; bun test\nHELP\n)\" && vitest --run",
		},
		{
			name:    "unsupported here string is conservative",
			command: "cat <<< 'input; bun test' && vitest --run",
		},
		{
			name:    "line continuation alone is not a heredoc delimiter",
			command: "cat <<\\\n\n\nbun test",
		},
		{
			name:    "empty quoted heredoc delimiter",
			command: "cat <<''\nbun test\n\nvitest --run",
		},
		{
			name:    "literal command after empty quoted heredoc delimiter",
			command: "cat <<''\nexample\n\nbun test",
			want:    true,
		},
		{
			name:    "grouping is not a supported command prefix",
			command: "(printf example; bun test) && vitest --run",
		},
		{
			name:    "continued logical and operator",
			command: "printf ready &\\\n& bun test",
			want:    true,
		},
		{
			name:    "continued logical or operator",
			command: "false |\\\n| bun test",
			want:    true,
		},
		{
			name:    "multiple continuations inside logical operator",
			command: "printf ready &\\\n\\\n& bun test",
			want:    true,
		},
		{
			name:    "single continued pipe is not a supported prefix",
			command: "printf ready |\\\nbun test",
		},
		{
			name:    "single continued background operator is not a supported prefix",
			command: "printf ready &\\\nbun test",
		},
		{
			name:    "whitespace prevents continued operator pairing",
			command: "printf ready &\\\n & bun test",
		},
		{
			name:    "escaped ampersand cannot complete a continued operator",
			command: "printf ready &\\\n\\& bun test",
		},
		{
			name:    "escaped pipe cannot complete a continued operator",
			command: "printf ready |\\\n\\| bun test",
		},
		{
			name:    "escaped first ampersand remains a word",
			command: "printf ready \\&\\\n& bun test",
		},
		{
			name:    "quoted continued operator remains opaque",
			command: "printf '%s' '&\\\n& bun test' && vitest --run",
		},
		{
			name:    "double quoted continued operator remains opaque",
			command: "printf '%s' \"&\\\n& bun test\" && vitest --run",
		},
		{
			name:    "continued operators in heredoc remain input",
			command: "cat <<'EOF'\nexample &\\\n& bun test\nEOF\nvitest --run",
		},
		{
			name:    "single pipe is not a supported command prefix",
			command: "echo example | bun test",
		},
		{
			name:    "newline after a single pipe is not a fresh command",
			command: "echo example | # still a pipeline\nbun test",
		},
		{
			name:    "command after pipeline still has supported separator",
			command: "echo example |\nvitest --run; bun test",
			want:    true,
		},
		{
			name:    "redirection is not a supported command prefix",
			command: "<input bun test",
		},
	}
	for _, operator := range []string{">>&", ">>|", ">!", ">>!", ">&!", ">>&!", "&>", "&>>", "&\\\n>", "&>\\\n>"} {
		cases = append(cases,
			scriptCase{
				name:    "multichar redirect keeps keyword function opaque " + operator,
				command: operator + ` /dev/null function prepare { :; bun test; }; printf "DONE\n"; whence -w prepare`,
			},
			scriptCase{
				name:    "literal command after multichar redirected function " + operator,
				command: operator + " /dev/null function prepare { :; bun test; }\nbun test",
				want:    true,
			},
			scriptCase{
				name:    "multichar redirect preserves ordinary function argument " + operator,
				command: operator + ` /dev/null printf function; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "multichar redirected function preserves earlier pipeline evidence " + operator,
				command: "bun test | " + operator + " /dev/null function prepare { :; }\nprintf done",
				want:    true,
			},
			scriptCase{
				name:    "multichar redirect preserves compound substitution rejection " + operator,
				command: "for mode (native) :\nprintf '%s\\n' $(" + operator + ` /dev/null case x in x) printf SAFE;; y) :; bun test;; esac); printf 'AFTER\n'`,
			},
			scriptCase{
				name:    "literal command after ordinary multichar redirected substitution " + operator,
				command: `printf '%s\n' "$(` + operator + ` /dev/null printf SAFE)"; bun test`,
				want:    true,
			},
		)
	}
	for _, operator := range []string{"&>", "&>>", "&\\\n>", "&>\\\n>"} {
		cases = append(cases,
			scriptCase{
				name:    "combined redirect preserves function argument " + operator,
				command: "echo " + operator + "output function; bun test",
				want:    true,
			},
			scriptCase{
				name:    "adjacent combined redirect preserves function argument " + operator,
				command: "echo" + operator + "output function; bun test",
				want:    true,
			},
			scriptCase{
				name:    "combined redirect preserves ordinary substitution argument " + operator,
				command: `echo "$(printf %s ` + operator + `log case)"; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "adjacent combined redirect preserves ordinary substitution argument " + operator,
				command: `echo "$(printf %s` + operator + `log case)"; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "combined redirect preserves ordinary function body argument " + operator,
				command: `prepare() { printf %s ` + operator + `log case; bun test; }; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "combined redirect cannot expose function body argument " + operator,
				command: `prepare() { printf %s ` + operator + `log case; bun test; }; printf done`,
			},
		)
	}
	// Direct function headers use shell-word grammar, not assignment-name
	// grammar. Exercise both their opaque scopes and real following commands.
	for _, name := range []string{"prepare:tests", "123prepare", "prepare+tests", "@prepare", "-prepare"} {
		cases = append(cases,
			scriptCase{
				name:    "nonidentifier function body " + name,
				command: name + `() { :; bun test; }; vitest --run`,
			},
			scriptCase{
				name:    "literal command after nonidentifier function " + name,
				command: name + `() { :; bun test; }; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "unsupported compound function body " + name,
				command: name + `() if true; then :; bun test; fi; vitest --run`,
			},
			scriptCase{
				name:    "nonidentifier assignment remains invalid " + name,
				command: name + `=native bun test`,
			},
		)
	}
	for _, prefix := range []string{"noglob", "nocorrect", "command", "builtin", "exec", "command -p", "command --", "exec -a helper", "noglob command", "time -p noglob command"} {
		cases = append(cases,
			scriptCase{
				name:    "command modified function " + prefix,
				command: prefix + ` prepare() { :; bun test; }; vitest --run`,
			},
			scriptCase{
				name:    "real command after modified function " + prefix,
				command: prefix + ` prepare() { :; bun test; }; bun test`,
				want:    true,
			},
		)
	}
	for _, operator := range []string{"##", "%", "%%"} {
		cases = append(cases,
			scriptCase{
				name:    "quoted removal pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'}"; : ); bun test; # '}"; printf done`,
			},
			scriptCase{
				name:    "outer command after quoted removal pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'}"; : ); bun test; # '}"; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "ordinary quoted removal pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'quoted pattern'}"; bun test`,
				want:    true,
			},
		)
	}
	for _, operator := range []string{"^", "^^", ",", ",,"} {
		cases = append(cases,
			scriptCase{
				name:    "quoted case conversion pattern " + operator,
				command: `x=value; printf '%s\n' "${x` + operator + `'}"; : ); bun test; # '}"; printf done`,
			},
			scriptCase{
				name:    "outer command after quoted case conversion pattern " + operator,
				command: `x=value; printf '%s\n' "${x` + operator + `'}"; : ); bun test; # '}"; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "unclosed case conversion pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'pattern}"; bun test`,
			},
		)
	}
	for _, option := range []string{"-v", "-V", "-pv", "-pV"} {
		cases = append(cases,
			scriptCase{
				name:    "command query preserves following Bun command " + option,
				command: `command ` + option + ` function; bun test`,
				want:    true,
			},
			scriptCase{
				name:    "command query operands are not Bun evidence " + option,
				command: `command ` + option + ` function bun test; printf done`,
			},
		)
	}
	for _, operator := range []string{"//", "/#", "/%"} {
		cases = append(cases,
			scriptCase{
				name:    "quoted replacement pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'}"; : ); bun test; # '/}"; printf done`,
			},
			scriptCase{
				name:    "outer command after quoted replacement pattern " + operator,
				command: `printf '%s\n' "${VALUE` + operator + `'}"; : ); bun test; # '/}"; bun test`,
				want:    true,
			},
		)
	}
	for _, prefix := range []struct {
		name string
		text string
		tail string
	}{
		{"named coprocess", "coproc worker {", "wait"},
		{"bracket conditional", "if [[ 1 = 1 ]] {", "printf done"},
		{"bracket while", "while [[ 1 = 1 ]] {", "printf done"},
		{"bracket until", "until [[ 1 = 1 ]] {", "printf done"},
		{"logical bracket conditional", "if [[ ready && ready ]] {", "printf done"},
		{"logical bracket disjunction", "if [[ ready || ready ]] {", "printf done"},
		{"negated bracket conditional", "if ! [[ -e missing ]] {", "printf done"},
		{"negated bracket while", "while ! [[ -e missing ]] {", "printf done"},
		{"negated bracket until", "until ! [[ -e missing ]] {", "printf done"},
		{"negated parenthesized conditional", "if ! (false) {", "printf done"},
		{"arithmetic short for", "for ((i=0; i<1; i++)) {", "printf done"},
		{"arithmetic short for nested expressions", "for ((i=0; i<(1+1); i++)) {", "printf done"},
		{"continued arithmetic short for", "for (\\\n(i=0; i<1; i++)) {", "printf done"},
		{"multiple iterator for", "for left right (one two) {", "printf done"},
		{"multiple iterator foreach", "foreach left right (one two) {", "printf done"},
		{"always cleanup", "{ :; } always {", "printf done"},
	} {
		body := prefix.text + ` function prepare { :; bun test; }; }; `
		cases = append(cases,
			scriptCase{
				name:    prefix.name + " keeps uninvoked function opaque",
				command: body + prefix.tail,
			},
			scriptCase{
				name:    prefix.name + " preserves following literal command",
				command: body + prefix.tail + "; bun test",
				want:    true,
			},
			scriptCase{
				name:    prefix.name + " preserves ordinary function argument",
				command: prefix.text + ` printf '%s\n' function; }; bun test`,
				want:    true,
			},
		)
	}
	// These are inert detection fixtures, including modern Bash grammar that
	// need not be supported by the host shell.
	for _, prefix := range []struct {
		name string
		text string
		tail string
	}{
		{"delimiter-free for", "for arg do", "done; "},
		{"delimiter-free select", "select arg do", "done; "},
		{"time option terminator", "time --", ""},
		{"portable time option terminator", "time -p --", ""},
		{"named conditional coprocess", "coproc worker if", "then :; fi; wait; "},
	} {
		cases = append(cases,
			scriptCase{
				name:    prefix.name + " keeps uninvoked keyword function opaque",
				command: prefix.text + ` function prepare { :; bun test; }; ` + prefix.tail + "vitest --run",
			},
			scriptCase{
				name:    prefix.name + " preserves following literal command",
				command: prefix.text + ` function prepare { :; bun test; }; ` + prefix.tail + "bun test",
				want:    true,
			},
			scriptCase{
				name:    prefix.name + " preserves ordinary function argument",
				command: prefix.text + ` printf function; ` + prefix.tail + "bun test",
				want:    true,
			},
			scriptCase{
				name:    prefix.name + " keeps quoted function text opaque",
				command: prefix.text + ` printf '%s' 'function prepare { :; bun test; }'; ` + prefix.tail + "vitest --run",
			},
			scriptCase{
				name:    prefix.name + " does not broaden literal Bun prefixes",
				command: prefix.text + ` bun test; ` + prefix.tail + "vitest --run",
			},
		)
	}
	cases = append(cases,
		scriptCase{
			name:    "for explicit word list does not reserve function argument",
			command: `for arg in do function; do printf done; done; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "select explicit word list does not reserve function argument",
			command: `select arg in do function; do printf done; done; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "ordinary time terminator argument is not a function prefix",
			command: `printf time -- function; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "ordinary coproc argument is not a compound prefix",
			command: `printf coproc worker if function; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "named coprocess case keeps uninvoked function opaque",
			command: `coproc worker case x in x) function prepare { :; bun test; };; esac; wait; vitest --run`,
		},
		scriptCase{
			name:    "named coprocess case preserves following literal command",
			command: `coproc worker case x in x) function prepare { :; bun test; };; esac; wait; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "named coprocess case pattern is not a function declaration",
			command: `coproc worker case x in function) :;; *) :;; esac; wait; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "named coprocess case keeps quoted command pattern opaque",
			command: `coproc worker case x in 'x; bun test') :;; esac; wait; vitest --run`,
		},
		scriptCase{
			name:    "timing terminator preserves case pattern tracking",
			command: `time -- case x in function) :;; *) :;; esac; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "delimiter-free loop preserves case pattern tracking",
			command: `for arg do case x in function) :;; *) :;; esac; done; bun test`,
			want:    true,
		},
		scriptCase{
			name:    "named coprocess conditional keeps logical operands opaque",
			command: `coproc worker [[ ready && bun test ]]; wait; vitest --run`,
		},
		scriptCase{
			name:    "named coprocess conditional preserves following literal command",
			command: `coproc worker [[ ready && function ]]; wait; bun test`,
			want:    true,
		},
	)
	for _, descriptor := range []string{"0", "12", "1\\\n2"} {
		cases = append(cases,
			scriptCase{
				name:    "descriptor heredoc body remains input " + descriptor,
				command: "cat " + descriptor + "<<-'EOF'\n\tbun test\n\tEOF\nprintf done",
			},
			scriptCase{
				name:    "command follows descriptor heredoc " + descriptor,
				command: "cat " + descriptor + "<\\\n<-'EOF'\n\tbun test\n\tEOF\nbun test",
				want:    true,
			},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pkg, err := json.Marshal(map[string]any{
				"packageManager":  "bun@1.3.5",
				"devDependencies": map[string]string{"vitest": "*", "@types/bun": "*"},
				"scripts":         map[string]string{"test": tc.command},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeBunFiles(t, root, map[string]string{
				"package.json": string(pkg),
				"bun.lock":     "{}",
				"math.test.ts": `import { test } from 'vitest'; test('case', () => {});`,
			})
			detection, ok := New().Detect(root)
			if ok != tc.want || ok && detection.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", detection, ok, tc.want, root)
			}
		})
	}
}

func BenchmarkRunsBunTestsBracketWords(b *testing.B) {
	for _, size := range []int{500, 1000, 2000, 4000} {
		words := `printf '%s\n' ` + strings.Repeat("a[ ", size) + strings.Repeat("a] ", size)
		for _, scope := range []struct {
			name   string
			source string
		}{
			{"command", words + "; bun test"},
			{"function", "prepare() { " + words + "; }; bun test"},
			{"substitution", `printf "$(` + words + `)"; bun test`},
		} {
			b.Run(scope.name+"/"+strconv.Itoa(size), func(b *testing.B) {
				b.SetBytes(int64(len(scope.source)))
				b.ReportAllocs()
				for range b.N {
					if !runsBunTests(scope.source) {
						b.Fatal("literal following Bun command was not detected")
					}
				}
			})
		}
	}
}
