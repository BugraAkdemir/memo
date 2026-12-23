package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"golang.org/x/net/idna"
	"memo/internal/truncate"
	"memo/internal/websearch"
)

type FetchPageArgs struct {
	URL string `json:"url"`
	// Offset and MaxChars read a long page in parts; the end of a cut result
	// says which offset comes next.
	Offset   int `json:"offset,omitempty"`
	MaxChars int `json:"max_chars,omitempty"`
}

// How many characters of a page one call returns.
const (
	fetchPartChars    = 8000
	maxFetchPartChars = 20000
)

// websearchFetch is a package var (not a direct websearch.Fetch call) so
// tests can substitute a fake and exercise FetchPage's own logic (budget
// check, error wrapping, empty-content message) without hitting the network.
var websearchFetch = websearch.Fetch

// browserInstallChecker is the optional extra capability
// *internal/browserengine.Manager has beyond plain websearch.BrowserFetcher
// (which only needs Fetch). Checked via a type assertion below rather than
// widening BrowserFetcher itself, so websearch stays agnostic of anything
// beyond "can this thing fetch a page."
type browserInstallChecker interface {
	IsInstalled(ctx context.Context) bool
}

// browserEngineMissing reports whether an empty fetch result is explained by
// "no browser engine installed" specifically, as opposed to some other
// reason (a genuinely content-free page, an unconfigured websearch.Browser
// in a test, or a Browser adapter that doesn't expose install status at
// all). Only true in the one case worth telling the model — and by
// extension the user — about.
func browserEngineMissing(ctx context.Context) bool {
	checker, ok := websearch.Browser.(browserInstallChecker)
	if !ok {
		return false
	}
	return !checker.IsInstalled(ctx)
}

// mayOpen keeps an account without the Agent permission off this computer. Memo
// takes a request from here for its owner's, so this tool would read out the
// calendar, the memory and everything else the account itself is refused.
func mayOpen(ctx context.Context, address string) bool {
	return AgentAllowed(ctx) || !onThisComputer(address)
}

// onThisComputer reports whether an address can lead to this computer in a way that
// Memo's own API trusts (namesThisComputer in internal/webserver): a loopback
// address, the computer's own name, or a name without a dot such as localhost.
func onThisComputer(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return false // nothing is opened for it
	}
	host := u.Hostname()
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii // full-width digits and dots count as plain ones when it is opened
	}
	host = strings.TrimSuffix(host, ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	own, _ := os.Hostname()
	return !strings.Contains(host, ".") || strings.EqualFold(host, own)
}

func FetchPage(ctx context.Context, argsJSON json.RawMessage, _ string, _ func(string) error) (string, error) {
	var args FetchPageArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if args.URL == "" {
		return "", fmt.Errorf("url is required")
	}
	refused := T(
		"Bu hesap bu adresi açamaz: adres bu bilgisayara çıkabilir ve bunun için Agent izni gerekir. Kullanıcıya bunu söyle, başka bir adresle deneme.",
		"This account may not open this address: it can lead to this computer, and that needs the Agent permission. Tell the user so, and do not try another address for it.",
	)
	if !mayOpen(ctx, args.URL) {
		return refused, nil
	}

	if ok, tried := reserveFetchDomain(ctx, args.URL); !ok {
		return fmt.Sprintf(T(
			"Deneme hakkı doldu: bu turda %d farklı kaynak denendi (limit %d) ve hiçbiri alakalı değildi. Kullanıcıya alakalı bir kaynak bulunamadığını söyle, yeni bir siteye geçmeyi bırak — daha önce denenen bir sitenin başka bir sayfasını (aynı domain) yine de getirebilirsin.",
			"Fetch budget exhausted: %d different sources were already tried this turn (limit %d) and none were relevant. Tell the user you could not find a relevant source and stop trying new domains — you may still fetch a different page on a domain already tried this turn.",
		), tried, maxFetchDomains), nil
	}

	page, err := websearchFetch(ctx, args.URL)
	if err != nil {
		return "", fmt.Errorf(T("sayfa getirilemedi: %w", "could not fetch page: %w"), err)
	}
	if !mayOpen(ctx, page.URL) { // a page elsewhere led here
		return refused, nil
	}
	if page.Content == "" {
		if browserEngineMissing(ctx) {
			return T(
				"Bu sayfa muhtemelen JavaScript ile render ediliyor ve okuyabilmek için bir tarayıcı motoru (Chromium) gerekiyor, ama şu an kurulu değil. Kullanıcıya bunu söyle, Ayarlar'dan tek tıkla kurabileceğini belirt ve kurmak isteyip istemediğini sor — ya da bunun yerine farklı bir kaynak dene.",
				"This page is likely JavaScript-rendered and needs a browser engine to read, which isn't installed right now. Tell the user this, mention they can install it from Settings with one click, and ask if they'd like to — or try a different source instead.",
			), nil
		}
		return T(
			"Bu sayfadan okunabilir bir içerik alınamadı (JavaScript ile render ediliyor olabilir ya da erişim engellenmiş olabilir). Arama sonuçlarından farklı bir kaynağı dene.",
			"This page returned no readable content (it may be JavaScript-rendered or blocked). Try a different source from the search results.",
		), nil
	}

	full := page.Full
	if full == "" {
		full = page.Content
	}
	limit := args.MaxChars
	if limit <= 0 {
		limit = fetchPartChars
	}
	text, from, to, total := truncate.Part(full, args.Offset, min(limit, maxFetchPartChars))
	switch {
	case text == "":
		return fmt.Sprintf(T(
			"Sayfa %d karakter; offset=%d sayfanın dışında.",
			"The page has %d characters; offset=%d is past its end.",
		), total, args.Offset), nil
	case to < total:
		// Without this a model takes the first part for the whole page and
		// reports that something "is not documented".
		text += "\n\n" + fmt.Sprintf(T(
			"(Sayfanın %d–%d arası karakterleri, toplam %d. Devamı için aynı adresi offset=%d ile yeniden getir.)",
			"(Characters %d–%d of %d. For the rest, fetch the same address again with offset=%d.)",
		), from, to, total, to)
	case from > 0:
		text += "\n\n" + fmt.Sprintf(T("(Sayfanın sonu: %d–%d / %d.)", "(End of the page: characters %d–%d of %d.)"), from, to, total)
	}

	if page.UsedBrowser {
		note := T(
			"(Not: bu içerik gerçek bir tarayıcı motoruyla (headless Chromium) JavaScript çalıştırılarak render edildi — hızlı statik istek bu sayfada boş dönmüştü.)",
			"(Note: this content was rendered by an actual browser engine (headless Chromium) executing JavaScript — the fast static request came back empty for this page.)",
		)
		return fmt.Sprintf("# %s\n%s\n%s\n\n%s", page.Title, page.URL, note, text), nil
	}
	return fmt.Sprintf("# %s\n%s\n\n%s", page.Title, page.URL, text), nil
}
