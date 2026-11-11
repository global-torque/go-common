//nolint:gochecknoglobals
package configurator

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"text/template"

	"github.com/jinzhu/copier"
	"github.com/kelseyhightower/envconfig"
)

const (
	//nolint: lll
	defaultTableFormatSplit = `{{range .}}{{usage_key .}},{{usage_type .}},{{usage_default .}},{{usage_required .}},{{usage_description .}}
{{end}}`

	mdFormat = `| KEY	| TYPE	| DEFAULT	| REQUIRED	| DESCRIPTION	|
| 	| 	| 	| 	| 	|
{{range .}}| {{ usage_key . }}	| {{usage_type .}}	| {{usage_default .}}` +
		`	| {{usage_required .}}	| {{usage_description .}}	|
{{end}}`
)

const (
	usageKeyIndex         = 0
	usageTypeIndex        = 1
	usageDefaultIndex     = 2
	usageRequiredIndex    = 3
	usageDescriptionIndex = 4
)

var copierOption = copier.Option{IgnoreEmpty: true, DeepCopy: true}

type config struct {
	prefix string
	conf   any
}

// Configurator is a struct for getting/setting a configuration
type Configurator struct {
	mu        sync.Mutex
	configMap map[string]config
}

// NewConfigurator returns a new instance of Configurator
func NewConfigurator(configs ...Configuration) *Configurator {
	c := &Configurator{
		configMap: map[string]config{},
	}

	for _, cfg := range configs {
		c.Set(cfg.Name, cfg.Config)
	}

	return c
}

// Set sets a new configuration to a config map
func (c *Configurator) Set(key string, conf any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.configMap[key] = config{conf: conf}
}

// Get returns or creates a Configuration.
func (c *Configurator) Get(key string, conf any) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	configuration, exists := c.configMap[key]
	if exists {
		err := copier.CopyWithOption(conf, configuration.conf, copierOption)
		if err != nil {
			return nil, fmt.Errorf("copy configuration %q: %w", key, err)
		}

		return conf, nil
	}

	err := NewConfiguration(conf)
	if err != nil {
		return nil, fmt.Errorf("load configuration %q: %w", key, err)
	}

	c.configMap[key] = config{conf: conf}

	return conf, nil
}

// MustGet is Get with panic-on-error semantics for app startup code.
func (c *Configurator) MustGet(key string, conf any) any {
	cfg, err := c.Get(key, conf)
	if err != nil {
		panic(err)
	}

	return cfg
}

// New sets a new configuration.
func (c *Configurator) New(key string, conf any, prefixes ...string) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	err := NewConfiguration(conf, prefixes...)
	if err != nil {
		return nil, fmt.Errorf("load configuration %q: %w", key, err)
	}

	prefix := ""

	if len(prefixes) > 0 {
		prefix = prefixes[0]
	}

	c.configMap[key] = config{conf: conf, prefix: prefix}

	return conf, nil
}

// MustNew is New with panic-on-error semantics for app startup code.
func (c *Configurator) MustNew(key string, conf any, prefixes ...string) any {
	cfg, err := c.New(key, conf, prefixes...)
	if err != nil {
		panic(err)
	}

	return cfg
}

func (c *Configurator) Print() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var b bytes.Buffer

	padding := 4
	tabs := tabwriter.NewWriter(&b, 1, 0, padding, ' ', 0)

	s := ""
	buf := bytes.NewBufferString(s)

	for _, v := range c.configMap {
		err := envconfig.Usagef(v.prefix, v.conf, buf, defaultTableFormatSplit)
		if err != nil {
			return fmt.Errorf("render envconfig usage: %w", err)
		}
	}

	bufLines := strings.Split(buf.String(), "\n")
	newSlice := make([][]string, 0, len(bufLines))

	for _, line := range bufLines {
		arrays := strings.Split(line, ",")
		if len(arrays) < 1 {
			continue
		}

		newSlice = append(newSlice, arrays)
	}

	tmpl, err := prepareTemplate(mdFormat)
	if err != nil {
		return err
	}

	err = tmpl.Execute(tabs, newSlice)
	if err != nil {
		return fmt.Errorf("execute envconfig usage template: %w", err)
	}

	err = tabs.Flush()
	if err != nil {
		return fmt.Errorf("flush envconfig usage table: %w", err)
	}

	bytes := b.Bytes()
	lines := 0

	for i, b := range bytes {
		if b == '\n' {
			lines++
		}

		if lines == 1 && b == ' ' {
			bytes[i] = '-'
		}
	}

	_, err = io.Copy(os.Stdout, &b)
	if err != nil {
		return fmt.Errorf("write envconfig usage: %w", err)
	}

	return nil
}

func (c *Configurator) MustPrint() {
	err := c.Print()
	if err != nil {
		panic(err)
	}
}

func findElementByIndex(slice []string, index int) string {
	for i, v := range slice {
		if i == index {
			return v
		}
	}

	return ""
}

func prepareTemplate(format string) (*template.Template, error) {
	// Specify the default usage template functions
	functions := template.FuncMap{
		"usage_key":         func(v []string) string { return findElementByIndex(v, usageKeyIndex) },
		"usage_type":        func(v []string) string { return findElementByIndex(v, usageTypeIndex) },
		"usage_default":     func(v []string) string { return findElementByIndex(v, usageDefaultIndex) },
		"usage_required":    func(v []string) string { return findElementByIndex(v, usageRequiredIndex) },
		"usage_description": func(v []string) string { return findElementByIndex(v, usageDescriptionIndex) },
	}

	tmpl, err := template.New("envconfig").Funcs(functions).Parse(format)
	if err != nil {
		return nil, fmt.Errorf("parse envconfig usage template: %w", err)
	}

	return tmpl, nil
}
