package web

import (
	"bytes"
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
)

type Renderer struct {
	pages      map[string]*template.Template
	standalone map[string]*template.Template
}

func NewRenderer(staticPath string) (*Renderer, error) {
	funcs := template.FuncMap{
		"upper":     strings.ToUpper,
		"hasPrefix": strings.HasPrefix,
		"urlencode": url.QueryEscape,
		"staticPath": func() string {
			return staticPath
		},
		"downloadHref": func(u string) string {
			if strings.HasPrefix(u, "/download/") {
				return staticPath + u
			}
			return u
		},
		"toJSON": func(v any) string {
			b, _ := json.MarshalIndent(v, "", "  ")
			return string(b)
		},
		"inSlice": func(val string, list []string) bool {
			for _, x := range list {
				if x == val {
					return true
				}
			}
			return false
		},
		"safeURL": func(u string) template.URL {
			return template.URL(u)
		},
	}

	readTpl := func(name string) (string, error) {
		b, err := fs.ReadFile(EmbeddedFS, "templates/"+name)
		return string(b), err
	}

	baseSrc, err := readTpl("base.html")
	if err != nil {
		return nil, err
	}
	connSrc, err := readTpl("connection_methods.html")
	if err != nil {
		return nil, err
	}

	r := &Renderer{
		pages:      map[string]*template.Template{},
		standalone: map[string]*template.Template{},
	}

	layoutPages := []string{
		"dashboard.html", "users.html", "egress.html", "settings.html",
		"uplink-export.html", "update.html", "port-switch.html",
	}
	for _, name := range layoutPages {
		src, err := readTpl(name)
		if err != nil {
			return nil, err
		}
		t, err := template.New("base.html").Funcs(funcs).Parse(baseSrc)
		if err != nil {
			return nil, err
		}
		if _, err := t.New("connection_methods.html").Parse(connSrc); err != nil {
			return nil, err
		}
		if _, err := t.New(name).Parse(src); err != nil {
			return nil, err
		}
		r.pages[name] = t
	}

	standalonePages := []string{"login.html", "login-2fa.html", "guide-access.html", "howto.html"}
	for _, name := range standalonePages {
		src, err := readTpl(name)
		if err != nil {
			return nil, err
		}
		t, err := template.New(name).Funcs(funcs).Parse(src)
		if err != nil {
			return nil, err
		}
		if name == "howto.html" {
			if _, err := t.New("connection_methods.html").Parse(connSrc); err != nil {
				return nil, err
			}
		}
		r.standalone[name] = t
	}
	return r, nil
}

func (r *Renderer) Render(w http.ResponseWriter, status int, name string, data any) {
	r.RenderWithLang(w, status, name, "zh", data)
}

func (r *Renderer) RenderWithLang(w http.ResponseWriter, status int, name, lang string, data any) {
	if m, ok := data.(map[string]any); ok {
		m["Lang"] = lang
		m["IsEN"] = lang == "en"
	}
	var buf bytes.Buffer
	var err error
	if t, ok := r.pages[name]; ok {
		err = t.ExecuteTemplate(&buf, "base.html", data)
	} else if t, ok := r.standalone[name]; ok {
		err = t.ExecuteTemplate(&buf, name, data)
	} else {
		http.Error(w, "template not found: "+name, http.StatusInternalServerError)
		return
	}
	if err != nil {
		http.Error(w, "render error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	out := TranslateHTML(buf.String(), lang)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(out))
}
