// Package mailplugin implements the first-party, in-process SMTP notification plugin.
package mailplugin

import (
	"errors"
	"net"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
)

var (
	ErrConflict    = errors.New("邮箱配置已更新，请刷新后重试")
	ErrUnavailable = errors.New("邮箱配置暂不可用，请重试")
	ErrBusy        = errors.New("发件队列已满，请稍后重试")
	idPattern      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	hostLabel      = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

type Account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	From     string `json:"from"`
	Username string `json:"username"`
}

type Template struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

type Hook struct {
	AccountID  string   `json:"accountId"`
	To         string   `json:"to"`
	Events     []string `json:"events"`
	TemplateID string   `json:"templateId"`
}

type Config struct {
	Revision  int64      `json:"revision"`
	Enabled   bool       `json:"enabled"`
	Accounts  []Account  `json:"accounts"`
	Templates []Template `json:"templates"`
	Hook      Hook       `json:"hook"`
}

// Credentials are write-only. A retained secret cannot be redirected to a
// different host, port, login or transport by editing the public fields.
type Update struct {
	Config
	Passwords map[string]string `json:"passwords"`
}

type settings struct {
	Config
	Secrets map[string]string `json:"secrets"`
}

func (c Config) account(id string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

func newSettings(old settings, input Update) (settings, error) {
	c := input.Config
	if c.Revision != old.Revision {
		return settings{}, ErrConflict
	}
	if len(c.Accounts) > 20 || len(c.Templates) > 32 {
		return settings{}, errors.New("最多保存 20 个发件账号和 32 个模板")
	}
	if c.Accounts == nil {
		c.Accounts = []Account{}
	}
	if c.Templates == nil {
		c.Templates = []Template{}
	}
	seen := map[string]bool{}
	secrets := map[string]string{}
	for _, a := range c.Accounts {
		if seen[a.ID] || !idPattern.MatchString(a.ID) || !singleLine(a.Name, 120) || !validHost(a.Host) || a.Port < 1 || a.Port > 65535 || (a.Security != "tls" && a.Security != "starttls") || !validAddress(a.From) {
			return settings{}, errors.New("请核对账号名称、SMTP 主机、端口、加密方式和发件地址")
		}
		seen[a.ID] = true
		password, changed := input.Passwords[a.ID]
		if a.Username == "" {
			if password != "" {
				return settings{}, errors.New("使用授权码需要填写登录名")
			}
			continue
		}
		if !changed {
			if prev, ok := old.account(a.ID); ok && prev.Host == a.Host && prev.Port == a.Port && prev.Security == a.Security && prev.Username == a.Username && prev.From == a.From {
				password = old.Secrets[a.ID]
			}
		}
		if !singleLine(a.Username, 320) || password == "" || len(password) > 1024 || strings.ContainsAny(password, "\x00\r\n") {
			return settings{}, errors.New("请填写登录名及授权码；更换发件地址、登录名或 SMTP 连接后须重新输入授权码")
		}
		secrets[a.ID] = password
	}
	for id := range input.Passwords {
		if !seen[id] {
			return settings{}, errors.New("授权码未关联发件账号")
		}
	}
	templates := map[string]bool{}
	for _, t := range c.Templates {
		if templates[t.ID] || !idPattern.MatchString(t.ID) || !singleLine(t.Name, 120) || !validMessage(t.Subject, t.Body) {
			return settings{}, errors.New("模板名称、主题或正文无效")
		}
		templates[t.ID] = true
	}
	if c.Hook.Events == nil {
		c.Hook.Events = []string{}
	}
	h := c.Hook
	if h.AccountID != "" && !seen[h.AccountID] || h.TemplateID != "" && !templates[h.TemplateID] {
		return settings{}, errors.New("请先解除通知对该账号或模板的引用")
	}
	if h.To != "" && !validAddress(h.To) || len(h.Events) > 0 && (h.AccountID == "" || h.To == "") {
		return settings{}, errors.New("请为自动通知指定发件账号和单个有效收件地址")
	}
	events := map[string]bool{}
	for _, v := range h.Events {
		if eventLabels[v] == "" || events[v] {
			return settings{}, errors.New("通知事件无效或重复")
		}
		events[v] = true
	}
	c.Revision++
	return settings{Config: c, Secrets: secrets}, nil
}

func singleLine(s string, limit int) bool {
	return s != "" && len(s) <= limit && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, p := range strings.Split(host, ".") {
		if !hostLabel.MatchString(p) {
			return false
		}
	}
	return true
}

func validAddress(s string) bool {
	if !singleLine(s, 254) || strings.IndexFunc(s, func(r rune) bool { return r > 126 }) >= 0 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s && !strings.ContainsAny(s, "<> \t")
}

func validMessage(subject, body string) bool {
	return singleLine(subject, 240) && len(body) <= 32768 && strings.TrimSpace(body) != "" && !strings.ContainsRune(body, '\x00')
}
