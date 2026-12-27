package eject

import (
	"bytes"
	"fmt"
	"go/format"
	"path"
	"strings"
)

const (
	SourceModulePath        = "github.com/DonaldMurillo/gofastr-plugins"
	pluginhostImport        = SourceModulePath + "/pluginhost"
	frameworkPluginhostPath = "github.com/DonaldMurillo/gofastr/framework/pluginhost"
)

func srcDirOf(modulePath string) (string, error) {
	dir, ok := strings.CutPrefix(modulePath, SourceModulePath+"/")
	if !ok {
		return "", fmt.Errorf("eject: modulePath %q does not sit under %s", modulePath, SourceModulePath)
	}
	if dir == "" || strings.ContainsAny(dir, "/") {
		return "", fmt.Errorf("eject: modulePath %q does not name a top-level plugin directory", modulePath)
	}
	return dir, nil
}

func destImportPath(o Options, srcDir string) string {
	return path.Join(o.DestModule, path.Clean(o.DestDir), srcDir)
}

func rewriteGo(src []byte, srcDir, destImport, rel string) ([]byte, error) {
	out := bytes.ReplaceAll(src, []byte(`"`+pluginhostImport+`"`), []byte(`"`+frameworkPluginhostPath+`"`))
	out = bytes.ReplaceAll(out, []byte(`"`+SourceModulePath+`/`+srcDir+`"`), []byte(`"`+destImport+`"`))
	out = bytes.ReplaceAll(out, []byte(`"`+SourceModulePath+`/`+srcDir+`/`), []byte(`"`+destImport+`/`))
	formatted, err := format.Source(out)
	if err != nil {
		return nil, fmt.Errorf("eject: rewrite left %s unparseable: %w", rel, err)
	}
	return formatted, nil
}

func ensureNoGofastrPluginsRefs(files []File) error {
	const needle = SourceModulePath + "/"
	for _, f := range files {
		if strings.HasSuffix(f.Src, ".go") && bytes.Contains(f.Content, []byte(needle)) {
			return fmt.Errorf("eject: %s still references %s after rewrite; add a rewrite rule or drop the import", f.Rel, needle)
		}
	}
	return nil
}
