package ssr

import "strings"

type hlTokenType string

const (
	hlComment  hlTokenType = "comment"
	hlString   hlTokenType = "string"
	hlNumber   hlTokenType = "number"
	hlKeyword  hlTokenType = "keyword"
	hlFunction hlTokenType = "function"

	maxHighlightBytes = 100_000
	hlCFamily         = "true false null undefined void return if else for while do switch case break continue new delete typeof instanceof in of this super class extends import export from as default"
)

type hlToken struct {
	From, To int
	Type     hlTokenType
}

type langDef struct {
	keywords              map[string]bool
	lineComment           []string
	blockOpen, blockClose string
	strings               string
}

func kwset(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

var hlLangs = map[string]langDef{
	"javascript": {kwset(hlCFamily + " var let const function async await yield try catch finally throw NaN Infinity"), []string{"//"}, "/*", "*/", "\"'`"},
	"typescript": {kwset(hlCFamily + " var let const function async await yield try catch finally throw NaN Infinity interface type enum namespace declare readonly public private protected implements abstract keyof infer number string boolean any unknown never"), []string{"//"}, "/*", "*/", "\"'`"},
	"go":         {kwset("func var const type struct interface map chan package import return if else for range switch case default break continue goto fallthrough defer go select nil true false iota make new len cap append copy delete panic recover string int int64 int32 float64 bool byte rune error"), []string{"//"}, "/*", "*/", "\"`"},
	"python":     {kwset("def class return if elif else for while break continue pass import from as with try except finally raise yield lambda global nonlocal assert del in is not and or None True False self async await print len range"), []string{"#"}, "", "", "\"'"},
	"rust":       {kwset("fn let mut const static struct enum trait impl mod use pub crate self super return if else match for while loop break continue where as dyn ref move unsafe async await true false None Some Ok Err Box Vec String str i32 i64 u32 u64 usize f64 bool char println"), []string{"//"}, "/*", "*/", "\""},
	"json":       {kwset("true false null"), nil, "", "", "\""},
	"css":        {kwset("important inherit initial unset none auto"), nil, "/*", "*/", "\"'"},
	"sql":        {kwset("SELECT FROM WHERE INSERT INTO VALUES UPDATE SET DELETE CREATE TABLE DROP ALTER ADD JOIN LEFT RIGHT INNER OUTER ON GROUP BY ORDER HAVING LIMIT OFFSET AS AND OR NOT NULL IS IN LIKE BETWEEN DISTINCT COUNT SUM AVG MIN MAX PRIMARY KEY FOREIGN REFERENCES DEFAULT INDEX UNIQUE"), []string{"--"}, "/*", "*/", "'"},
	"bash":       {kwset("if then else elif fi for while do done case esac in function return break continue local export readonly declare echo cd exit set unset source true false"), []string{"#"}, "", "", "\"'"},
	"html":       {map[string]bool{}, nil, "<!--", "-->", "\"'"},
	"markdown":   {keywords: map[string]bool{}},
}

var hlAliases = map[string]string{
	"js": "javascript", "jsx": "javascript", "mjs": "javascript", "node": "javascript",
	"ts": "typescript", "tsx": "typescript",
	"py": "python", "py3": "python",
	"rs": "rust",
	"sh": "bash", "shell": "bash", "zsh": "bash", "console": "bash",
	"golang": "go", "yml": "json", "htm": "html", "md": "markdown",
}

func normalizeLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if a, ok := hlAliases[l]; ok {
		return a
	}
	return l
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isIdentStart(b byte) bool {
	return b == '_' || b == '$' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
func isIdentPart(b byte) bool { return isIdentStart(b) || isDigit(b) }
func isHexDigit(b byte) bool  { return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') }

func highlightCode(code, lang string) []hlToken {
	d, ok := hlLangs[normalizeLang(lang)]
	if !ok || len(code) > maxHighlightBytes {
		return nil
	}
	var out []hlToken
	n := len(code)
scan:
	for i := 0; i < n; {
		c := code[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		for _, lc := range d.lineComment {
			if lc != "" && strings.HasPrefix(code[i:], lc) {
				j := i + len(lc)
				for j < n && code[j] != '\n' {
					j++
				}
				out = append(out, hlToken{i, j, hlComment})
				i = j
				continue scan
			}
		}
		if d.blockOpen != "" && strings.HasPrefix(code[i:], d.blockOpen) {
			to := n
			if end := strings.Index(code[i+len(d.blockOpen):], d.blockClose); end >= 0 {
				to = i + len(d.blockOpen) + end + len(d.blockClose)
			}
			out = append(out, hlToken{i, to, hlComment})
			i = to
			continue
		}
		if d.strings != "" && strings.IndexByte(d.strings, c) >= 0 {
			j, closed := i+1, false
			for j < n {
				if code[j] == '\\' {
					j += 2
					continue
				}
				if code[j] == '\n' && c != '`' {
					break
				}
				if code[j] == c {
					j++
					closed = true
					break
				}
				j++
			}
			if closed || c == '`' {
				out = append(out, hlToken{i, min(j, n), hlString})
				i = min(j, n)
				continue
			}
			i++
			continue
		}
		if isDigit(c) || (c == '.' && i+1 < n && isDigit(code[i+1])) {
			if j := scanNumber(code, i); j > i {
				out = append(out, hlToken{i, j, hlNumber})
				i = j
				continue
			}
		}
		if isIdentStart(c) {
			j := i + 1
			for j < n && isIdentPart(code[j]) {
				j++
			}
			if d.keywords[code[i:j]] {
				out = append(out, hlToken{i, j, hlKeyword})
			} else {
				k := j
				for k < n && (code[k] == ' ' || code[k] == '\t') {
					k++
				}
				if k < n && code[k] == '(' {
					out = append(out, hlToken{i, j, hlFunction})
				}
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func scanNumber(code string, i int) int {
	n, j := len(code), i
	if code[j] == '0' && j+1 < n {
		var ok func(byte) bool
		switch code[j+1] {
		case 'x', 'X':
			ok = isHexDigit
		case 'b', 'B':
			ok = func(b byte) bool { return b == '0' || b == '1' }
		case 'o', 'O':
			ok = func(b byte) bool { return b >= '0' && b <= '7' }
		}
		if ok != nil {
			k := j + 2
			for k < n && (ok(code[k]) || code[k] == '_') {
				k++
			}
			if k > j+2 {
				return k
			}
		}
	}
	for j < n && (isDigit(code[j]) || code[j] == '_') {
		j++
	}
	if j+1 < n && code[j] == '.' && isDigit(code[j+1]) {
		for j++; j < n && (isDigit(code[j]) || code[j] == '_'); j++ {
		}
	}
	if j < n && (code[j] == 'e' || code[j] == 'E') {
		k := j + 1
		if k < n && (code[k] == '+' || code[k] == '-') {
			k++
		}
		if k < n && isDigit(code[k]) {
			for j = k; j < n && isDigit(code[j]); j++ {
			}
		}
	}
	return j
}
