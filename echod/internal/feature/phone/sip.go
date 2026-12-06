package phone

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// registerFor is how long a registration lasts before it is renewed. Short enough that a device that
// went away stops being rung soon, and long enough not to be chatty.
const registerFor = 5 * time.Minute

// line is one signed-in SIP account: the user agent, its transport, and the calls through it.
type line struct {
	acct Account
	host string // the provider's host, Server without its port
	ua   *sipgo.UserAgent
	dg   *diago.Diago
	prov *provider
	tran string // "tls" or "udp"
	port int
	door *door // a plain line's way in through the firewall for its server's calls (door.go)
}

// providerCiphers are what the TLS connection to the provider may use. VoIP.ms offers only RSA key
// exchange (TLS_RSA_WITH_AES_256_GCM_SHA384), which Go leaves out unless it is asked for by name. It
// is still encrypted and the certificate is still checked; what it lacks is forward secrecy, which the
// provider decides. The ECDHE suites come first so a provider that offers them gets them.
var providerCiphers = []uint16{
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
}

// open signs nothing in yet: it builds the user agent and starts answering what arrives on it.
// incoming is called for every call offered by the provider (provider.admits), on its own goroutine,
// and the call lasts as long as it runs.
func open(ctx context.Context, acct Account, fromLocal bool, incoming func(*diago.DialogServerSession)) (*line, error) {
	l := &line{acct: acct, tran: "tls"}
	def := 5061
	if acct.Plain {
		l.tran, def = "udp", 5060
	}
	l.host, l.port = acct.hostPort(def)
	l.prov = newProvider(l.host)

	host, server, err := localAddr(l.host)
	if err != nil {
		return nil, err
	}

	from := l.host
	if fromLocal {
		from = host
	}
	opts := []sipgo.UserAgentOption{
		// The From user is what the provider matches the account on, so it is the SIP username.
		sipgo.WithUserAgent(acct.Username),
		// The From domain is the provider's: Linphone's server drops a REGISTER from an address it
		// does not serve without a word. fromLocal is the device's own address, as it was before.
		sipgo.WithUserAgentHostname(from),
		sipgo.WithUserAgenTLSConfig(&tls.Config{ServerName: l.host, CipherSuites: providerCiphers, MinVersion: tls.VersionTLS12}),
		sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerLogger(sipLogger()), sip.WithTransportLayerReadFilter(newFramer().filter)),
	}
	ua, err := sipgo.NewUA(opts...)
	if err != nil {
		return nil, err
	}
	l.ua = ua

	tr := diago.Transport{Transport: l.tran, BindHost: host}
	if acct.Plain {
		// The port is picked here rather than left to the kernel in diago: diago's ready callback
		// returns before sipgo records an ephemeral port, so read after ServeBackground it was at times
		// still 0, and the door (door.go) never opened (the release review of #849).
		tr.BindPort = freeUDPPort(host)
	}
	if !acct.Plain {
		// Calls arrive over the connection the registration keeps open, so nothing ever connects to
		// this listener; diago still starts one, and a TLS listener cannot start without a
		// certificate. A throwaway one, never shown to anyone.
		cert, err := throwawayCert()
		if err != nil {
			ua.Close()
			return nil, err
		}
		tr.TLSConf = &tls.Config{Certificates: []tls.Certificate{cert}}
		tr.MediaSRTP = 1 // SDES, which is what a provider offers alongside SIP over TLS
	}

	// The listener is on the home network, so anything there can send it an INVITE. An Echo's firewall
	// lets in only the provider: the registration's own connection, and for a plain line its door
	// (door.go); a panel has no firewall of its own, so on a panel the check is made here
	// (checkCallSource): a call is only rung for when it came from the provider.
	offered := func(d *diago.DialogServerSession) {
		from := d.InviteRequest.MessageData.Source()
		if !l.prov.admits(from) {
			slog.Warn("phone: refused a call that did not come from the provider", "from", from)
			_ = d.Respond(sip.StatusForbidden, "Forbidden", nil)
			return
		}
		incoming(d)
	}

	quiet := slog.New(slog.NewTextHandler(slogWriter{}, &slog.HandlerOptions{Level: slog.LevelWarn}))
	l.dg = diago.NewDiago(ua, diago.WithTransport(tr), diago.WithLogger(quiet))
	if err := l.dg.ServeBackground(ctx, offered); err != nil {
		ua.Close()
		return nil, fmt.Errorf("phone: listening: %w", err)
	}
	if acct.Plain {
		if tr.BindPort == 0 {
			slog.Warn("phone: no free port was found for the plain line's listener; its calls may not get through the firewall")
		}
		l.door = openDoor(server, tr.BindPort)
	}
	return l, nil
}

// freeUDPPort is a UDP port free on host, found by binding one and letting it go, or 0 (the kernel then
// picks one in diago, unknown to the door).
func freeUDPPort(host string) int {
	c, err := net.ListenPacket("udp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
		return a.Port
	}
	return 0
}

func (l *line) close() {
	l.door.close()
	l.ua.Close()
}

func (l *line) uri(user string) (sip.Uri, error) {
	var u sip.Uri
	host := l.host
	if host == "" {
		host = l.acct.Server
	}
	s := fmt.Sprintf("sip:%s@%s:%d", user, host, l.port)
	if l.tran != "udp" {
		s += ";transport=" + l.tran
	}
	err := sip.ParseUri(s, &u)
	return u, err
}

// target is who a call is placed to, and where its INVITE is sent. The port stays out of the address:
// a provider takes a user at its domain for one of its own, but one with a port on it for somewhere to
// pass the call on to, and Linphone's server then never rings anybody and never says why. The port is
// still where the INVITE goes.
func (l *line) target(number string) (sip.Uri, string, error) {
	u, err := l.uri(number)
	if err != nil {
		return u, "", err
	}
	dest := net.JoinHostPort(u.Host, strconv.Itoa(u.Port))
	u.Port = 0
	return u, dest, nil
}

// register keeps the account signed in until ctx ends, and signs it out then. registered is called
// each time the provider accepts it.
func (l *line) register(ctx context.Context, registered func()) error {
	u, err := l.uri(l.acct.Username)
	if err != nil {
		return err
	}
	// RetryInterval is also how often diago registers again. On the first registration a plain line's
	// door is checked and put back if it has gone (door.keep).
	return l.dg.Register(ctx, u, diago.RegisterOptions{
		Username:      l.acct.Username,
		Password:      l.acct.Password,
		Expiry:        registerFor,
		RetryInterval: 30 * time.Second,
		OnRegistered: func() {
			l.door.keep()
			registered()
		},
	})
}

// dial places a call and returns once it is answered, refused, or ctx ends. Meanwhile the far end's
// network is listened to: ringing is called when it says the far end rings with nothing to hear (a 180,
// or a 183 without media), and early when it sends audio of its own before the answer (a 183 with
// media: its ringing tone, or an announcement such as "the number you have dialed is not available"),
// with the media to play it from. Either may be called more than once, and neither once the call is
// answered.
func (l *line) dial(ctx context.Context, number string, ringing func(), early func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	u, dest, err := l.target(number)
	if err != nil {
		return nil, err
	}
	d, err := l.dg.NewDialog(u, diago.NewDialogOptions{Transport: l.tran})
	if err != nil {
		return nil, err
	}
	// A retry with the login is a copy of this request, and keeps where it is sent.
	d.InviteRequest.SetDestination(dest)
	// The library cancels a call that rings with a CANCEL it builds itself, which has neither this
	// request's CSeq (after the login retry it is the second) nor where it is sent, so Linphone's
	// server ignored it and the far end rang on. The call is canceled here instead: the library gets a
	// context that outlives ctx, and ends when the far end answers the CANCEL with its 487.
	inv, endInvite := context.WithCancelCause(context.WithoutCancel(ctx))
	defer endInvite(nil)
	prov, done := make(chan struct{}), make(chan struct{})
	defer close(done)
	var first sync.Once
	stop := context.AfterFunc(ctx, func() {
		l.cancelInvite(d.UA.Client, d.InviteRequest, dest, prov, done)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			endInvite(sipgo.WaitAnswerForceCancelErr)
		}
	})
	defer stop()
	onResponse := func(res *sip.Response) error {
		slog.Info("phone: call progress", "status", res.StatusCode, "reason", res.Reason)
		if res.IsProvisional() {
			first.Do(func() { close(prov) })
		}
		if res.StatusCode == sip.StatusRinging || (res.StatusCode == sip.StatusSessionInProgress && len(res.Body()) == 0) {
			ringing()
		}
		return nil
	}
	err = d.Invite(inv, diago.InviteClientOptions{
		Username:         l.acct.Username,
		Password:         l.acct.Password,
		OnResponse:       onResponse,
		EarlyMediaDetect: true,
	})
	if errors.Is(err, diago.ErrClientEarlyMedia) {
		// The media is set up already: it plays until the far end answers, and the call goes on.
		early(&d.DialogMedia)
		err = d.WaitAnswer(inv, sipgo.AnswerOptions{
			Username:   l.acct.Username,
			Password:   l.acct.Password,
			OnResponse: onResponse,
		})
	}
	if err == nil {
		// The ACK, and later the BYE, go where the response's Record-Route says.
		l.routeViaServer(d.InviteResponse)
		err = d.Ack(ctx)
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("phone: dial failed", "err", err)
		}
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

// cancelInvite withdraws a call that has not been answered. A CANCEL may only follow the far end's first
// provisional response, so it waits for that (prov), and gives up when the call has ended (done) or
// nothing comes.
func (l *line) cancelInvite(cli *sipgo.Client, inv *sip.Request, dest string, prov, done <-chan struct{}) {
	select {
	case <-prov:
	case <-done:
		return
	case <-time.After(10 * time.Second):
		return
	}
	req := sip.NewRequest(sip.CANCEL, inv.Recipient)
	req.AppendHeader(sip.HeaderClone(inv.Via()))
	req.AppendHeader(sip.HeaderClone(inv.From()))
	req.AppendHeader(sip.HeaderClone(inv.To()))
	req.AppendHeader(sip.HeaderClone(inv.CallID()))
	req.AppendHeader(&sip.CSeqHeader{SeqNo: inv.CSeq().SeqNo, MethodName: sip.CANCEL})
	sip.CopyHeaders("Route", inv, req)
	req.SetSource(inv.Source())
	req.Laddr = inv.Laddr
	req.SetDestination(dest)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := cli.Do(ctx, req)
	switch {
	case err != nil:
		slog.Warn("phone: cancel failed", "err", err)
	default:
		slog.Info("phone: call canceled", "status", res.StatusCode)
	}
}

// routeViaServer points the first hop of the route a response records at the port this line signs in
// on. The route's first hop is where the ACK and the BYE are sent, and Linphone's proxies record their
// own ports there (5059, 5061), which this network blocks. The proxy listens on the port the account is
// signed in on as well, and passes the request on along the rest of the route, which stays as recorded.
func (l *line) routeViaServer(res *sip.Response) {
	if res == nil || l.tran == "udp" || l.port == 0 {
		return
	}
	hdrs := res.GetHeaders("Record-Route")
	if len(hdrs) == 0 {
		return
	}
	// The route a request takes is the Record-Route in reverse, so its first hop is the last one.
	last := len(hdrs) - 1
	v := strings.TrimSpace(hdrs[last].Value())
	i := strings.IndexByte(v, '<')
	if i < 0 {
		return
	}
	j := strings.IndexByte(v[i:], '>')
	if j < 0 {
		return
	}
	var u sip.Uri
	if sip.ParseUri(v[i+1:i+j], &u) != nil || u.Port == l.port || isLAN(u.Host) {
		return
	}
	slog.Info("phone: route moved to the server port", "from", u.Host+":"+strconv.Itoa(u.Port), "port", l.port, "hops", len(hdrs))
	u.Port = l.port
	v = "<" + u.String() + ">" + v[i+j+1:]
	keep := make([]sip.Header, 0, len(hdrs))
	for _, h := range hdrs[:last] {
		keep = append(keep, sip.NewHeader("Record-Route", strings.TrimSpace(h.Value())))
	}
	keep = append(keep, sip.NewHeader("Record-Route", v))
	for res.RemoveHeader("Record-Route") {
	}
	for _, h := range keep {
		res.AppendHeader(h)
	}
}

// isLAN is whether host is an address on a private network.
func isLAN(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback())
}

// withoutFeedback turns an offer of RTP/AVPF or RTP/SAVPF, as Linphone makes, into the plain
// profile diago answers. The feedback is only an extra: the answer leaves it out, and the caller goes
// without it.
func withoutFeedback(sdp []byte) []byte {
	lines := strings.Split(string(sdp), "\n")
	for i, ln := range lines {
		if !strings.HasPrefix(ln, "m=") {
			continue
		}
		f := strings.Fields(strings.TrimRight(ln, "\r"))
		if len(f) < 3 || (f[2] != "RTP/AVPF" && f[2] != "RTP/SAVPF") {
			continue
		}
		lines[i] = strings.Replace(ln, " "+f[2]+" ", " "+strings.TrimSuffix(f[2], "F")+" ", 1)
	}
	return []byte(strings.Join(lines, "\n"))
}

// mediaAddress moves the audio stream's own c= line, when it has one, up to the session's, which is
// the only one diago reads. Linphone puts its relay there and the phone's own address at the session,
// so diago would send to the phone's address at the relay's port, where nothing listens.
func mediaAddress(sdp []byte) []byte {
	lines := strings.Split(string(sdp), "\n")
	session, media := -1, -1
	section := "" // the m= line the c= lines below belong to, "" for the session
	for i, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "m="):
			section = ln
		case !strings.HasPrefix(ln, "c="):
		case section == "" && session < 0:
			session = i
		case strings.HasPrefix(section, "m=audio ") && media < 0:
			media = i
		}
	}
	if session < 0 || media < 0 {
		return sdp
	}
	lines[session] = lines[media]
	return []byte(strings.Join(lines, "\n"))
}

// localAddr is the address this device reaches the provider from, which is what goes into the call's
// media description. The provider sees past it (the home router's address), but it has to be one the
// device really has. server is the provider's address it is reached at.
func localAddr(provider string) (host string, server net.IP, err error) {
	c, err := net.Dial("udp", net.JoinHostPort(provider, "5060"))
	if err != nil {
		return "", nil, fmt.Errorf("phone: reaching %s: %w", provider, err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), c.RemoteAddr().(*net.UDPAddr).IP, nil
}

// providerLookup bounds the lookup of the provider's addresses when a call comes in.
const providerLookup = 5 * time.Second

// provider is where calls may come from: the addresses the server's name resolves to, looked up when
// the call arrives so a provider that moves is still recognized, and every address it has been seen at
// before, in earlier lookups. When the lookup fails those are what a call is checked against, so a
// broken name server does not refuse the provider. A response's source is never taken for the
// provider's: anything on the home network can send the listener a REGISTER's 200 it never asked for.
type provider struct {
	server string
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)

	mu    sync.Mutex
	known map[string]bool // net.IP.String of each address seen
}

func newProvider(server string) *provider {
	return &provider{server: server, lookup: net.DefaultResolver.LookupIPAddr, known: map[string]bool{}}
}

// admits is whether a call offered from source is rung for. Only a panel checks (checkCallSource).
func (p *provider) admits(source string) bool {
	return !checkCallSource || p.from(source)
}

// from is whether a request's source, the address it arrived from (host:port), is one of the
// provider's. A call over TLS arrives on the registration's own connection, and one over UDP from the
// server the registration went to.
func (p *provider) from(source string) bool {
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if s := net.ParseIP(p.server); s != nil {
		return s.Equal(ip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), providerLookup)
	defer cancel()
	addrs, err := p.lookup(ctx, p.server)
	if err != nil {
		slog.Warn("phone: looking up the provider for a call, going by where it was seen before", "server", p.server, "err", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range addrs {
		p.known[a.IP.String()] = true
	}
	return p.known[ip.String()]
}

// fromProvider is provider.from for a provider not seen before.
func fromProvider(server, source string) bool {
	return newProvider(server).from(source)
}

func throwawayCert() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(10 * 365 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// slogWriter sends the library's own warnings to the daemon's log, one line each.
type slogWriter struct{}

func (slogWriter) Write(b []byte) (int, error) {
	slog.Warn("phone: sip", "said", strings.TrimSpace(string(b)))
	return len(b), nil
}
