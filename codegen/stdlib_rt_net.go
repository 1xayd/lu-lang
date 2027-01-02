package codegen

// stdlibRTNet implements TCP/UDP sockets (Winsock loaded dynamically on
// Windows so generated programs need no extra link flags; POSIX sockets
// elsewhere) plus a minimal HTTP/1.1 client over plain HTTP.
const stdlibRTNet = `
/* ---------------- networking ---------------- */
#ifdef _WIN32
typedef SOCKET rt_sock_t;
#define RT_NO_SOCKET INVALID_SOCKET
typedef int (WSAAPI *RtWsaStartupFn)(WORD, LPWSADATA);
typedef int (WSAAPI *RtGetLastErrFn)(void);
typedef SOCKET (WSAAPI *RtSocketFn)(int, int, int);
typedef int (WSAAPI *RtBindFn)(SOCKET, const struct sockaddr*, int);
typedef int (WSAAPI *RtListenFn)(SOCKET, int);
typedef SOCKET (WSAAPI *RtAcceptFn)(SOCKET, struct sockaddr*, int*);
typedef int (WSAAPI *RtConnectFn)(SOCKET, const struct sockaddr*, int);
typedef int (WSAAPI *RtSendFn)(SOCKET, const char*, int, int);
typedef int (WSAAPI *RtRecvFn)(SOCKET, char*, int, int);
typedef int (WSAAPI *RtSendToFn)(SOCKET, const char*, int, int, const struct sockaddr*, int);
typedef int (WSAAPI *RtRecvFromFn)(SOCKET, char*, int, int, struct sockaddr*, int*);
typedef int (WSAAPI *RtCloseSockFn)(SOCKET);
typedef int (WSAAPI *RtSetSockOptFn)(SOCKET, int, int, const char*, int);
typedef int (WSAAPI *RtGetSockNameFn)(SOCKET, struct sockaddr*, int*);
typedef int (WSAAPI *RtGetAddrInfoFn)(const char*, const char*, const struct addrinfo*, struct addrinfo**);
typedef void (WSAAPI *RtFreeAddrInfoFn)(struct addrinfo*);
typedef const char* (WSAAPI *RtInetNtopFn)(int, const void*, char*, size_t);

static int rt_net_wsa_ready = 0;
static RtWsaStartupFn rt_p_WSAStartup;
static RtGetLastErrFn rt_p_WSAGetLastError;
static RtSocketFn rt_p_socket;
static RtBindFn rt_p_bind;
static RtListenFn rt_p_listen;
static RtAcceptFn rt_p_accept;
static RtConnectFn rt_p_connect;
static RtSendFn rt_p_send;
static RtRecvFn rt_p_recv;
static RtSendToFn rt_p_sendto;
static RtRecvFromFn rt_p_recvfrom;
static RtCloseSockFn rt_p_closesocket;
static RtSetSockOptFn rt_p_setsockopt;
static RtGetSockNameFn rt_p_getsockname;
static RtGetSockNameFn rt_p_getpeername;
static RtGetAddrInfoFn rt_p_getaddrinfo;
static RtFreeAddrInfoFn rt_p_freeaddrinfo;
static RtInetNtopFn rt_p_inet_ntop;

static int rt_net_init(void) {
    if (rt_net_wsa_ready) return rt_net_wsa_ready > 0;
    HMODULE h = LoadLibraryA("ws2_32.dll");
    if (!h) { rt_net_wsa_ready = -1; return 0; }
    rt_p_WSAStartup = (RtWsaStartupFn)(void*)GetProcAddress(h, "WSAStartup");
    rt_p_WSAGetLastError = (RtGetLastErrFn)(void*)GetProcAddress(h, "WSAGetLastError");
    rt_p_socket = (RtSocketFn)(void*)GetProcAddress(h, "socket");
    rt_p_bind = (RtBindFn)(void*)GetProcAddress(h, "bind");
    rt_p_listen = (RtListenFn)(void*)GetProcAddress(h, "listen");
    rt_p_accept = (RtAcceptFn)(void*)GetProcAddress(h, "accept");
    rt_p_connect = (RtConnectFn)(void*)GetProcAddress(h, "connect");
    rt_p_send = (RtSendFn)(void*)GetProcAddress(h, "send");
    rt_p_recv = (RtRecvFn)(void*)GetProcAddress(h, "recv");
    rt_p_sendto = (RtSendToFn)(void*)GetProcAddress(h, "sendto");
    rt_p_recvfrom = (RtRecvFromFn)(void*)GetProcAddress(h, "recvfrom");
    rt_p_closesocket = (RtCloseSockFn)(void*)GetProcAddress(h, "closesocket");
    rt_p_setsockopt = (RtSetSockOptFn)(void*)GetProcAddress(h, "setsockopt");
    rt_p_getsockname = (RtGetSockNameFn)(void*)GetProcAddress(h, "getsockname");
    rt_p_getpeername = (RtGetSockNameFn)(void*)GetProcAddress(h, "getpeername");
    rt_p_getaddrinfo = (RtGetAddrInfoFn)(void*)GetProcAddress(h, "getaddrinfo");
    rt_p_freeaddrinfo = (RtFreeAddrInfoFn)(void*)GetProcAddress(h, "freeaddrinfo");
    rt_p_inet_ntop = (RtInetNtopFn)(void*)GetProcAddress(h, "inet_ntop");
    if (!rt_p_WSAStartup || !rt_p_WSAGetLastError || !rt_p_socket || !rt_p_bind || !rt_p_listen ||
        !rt_p_accept || !rt_p_connect || !rt_p_send || !rt_p_recv || !rt_p_sendto || !rt_p_recvfrom ||
        !rt_p_closesocket || !rt_p_setsockopt || !rt_p_getsockname || !rt_p_getpeername ||
        !rt_p_getaddrinfo || !rt_p_freeaddrinfo || !rt_p_inet_ntop) {
        rt_net_wsa_ready = -1;
        return 0;
    }
    WSADATA wd;
    if (rt_p_WSAStartup(MAKEWORD(2, 2), &wd) != 0) { rt_net_wsa_ready = -1; return 0; }
    rt_net_wsa_ready = 1;
    return 1;
}
static void rt_net_closefd(rt_sock_t fd) {
    if (fd != INVALID_SOCKET) rt_p_closesocket(fd);
}
static int rt_net_last_err(void) { return rt_p_WSAGetLastError ? rt_p_WSAGetLastError() : 0; }
static int rt_net_is_timeout_err(int e) { return e == WSAETIMEDOUT || e == WSAEWOULDBLOCK; }
static int rt_net_is_conn_closed_err(int e) { return e == WSAECONNRESET || e == WSAECONNABORTED; }
#else
typedef int rt_sock_t;
#define RT_NO_SOCKET (-1)
static int rt_net_init(void) { return 1; }
static void rt_net_closefd(rt_sock_t fd) { if (fd >= 0) close(fd); }
static int rt_net_last_err(void) { return errno; }
static int rt_net_is_timeout_err(int e) { return e == EAGAIN || e == EWOULDBLOCK; }
static int rt_net_is_conn_closed_err(int e) { return e == ECONNRESET || e == EPIPE; }
#endif

static int rt_net_ntohs(int x) { return ((x & 0xFF) << 8) | ((x >> 8) & 0xFF); }

typedef struct RtNetSock { rt_sock_t fd; int closed; int listener; int udp; } RtNetSock;
static Val rt_box_socket(RtNetSock* x) { Val v = rt_nil(); v.tag = T_SOCKET; v.u.p = x; return v; }
static RtNetSock* rt_sock_from(Val v) {
    if (v.tag != T_SOCKET || !v.u.p) rt_die_msg("expected socket");
    return (RtNetSock*)v.u.p;
}
static RtNetSock* rt_sock_new(rt_sock_t fd, int listener, int udp) {
    RtNetSock* s = (RtNetSock*)gc_alloc(sizeof(RtNetSock));
    s->fd = fd; s->closed = 0; s->listener = listener; s->udp = udp;
    return s;
}

static const char* rt_net_host_arg(Val hostv, const char* what) {
    if (hostv.tag != T_STR || !hostv.u.s) {
        char m[96];
        snprintf(m, sizeof m, "%s expects a host string", what);
        rt_die_msg(m);
    }
    return (const char*)hostv.u.s->data;
}

static int rt_net_port_str(Val portv, char* buf, size_t cap) {
    if (portv.tag == T_INT) {
        if (portv.u.i < 0 || portv.u.i > 65535) return 0;
        snprintf(buf, cap, "%lld", (long long)portv.u.i);
        return 1;
    }
    if (portv.tag == T_FLOAT) {
        double d = portv.u.f;
        if (!(d >= 0 && d <= 65535) || d != floor(d)) return 0;
        snprintf(buf, cap, "%d", (int)d);
        return 1;
    }
    if (portv.tag == T_STR && portv.u.s && portv.u.s->len > 0 && (size_t)portv.u.s->len < cap) {
        memcpy(buf, portv.u.s->data, (size_t)portv.u.s->len);
        buf[portv.u.s->len] = 0;
        return 1;
    }
    return 0;
}

static struct addrinfo* rt_net_resolve_addrs(const char* host, const char* port, int socktype, int passive) {
    struct addrinfo hints;
    memset(&hints, 0, sizeof hints);
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = socktype;
    hints.ai_flags = passive ? AI_PASSIVE : 0;
    struct addrinfo* res = NULL;
    int r;
#ifdef _WIN32
    r = rt_p_getaddrinfo(host, port, &hints, &res);
#else
    r = getaddrinfo(host, port, &hints, &res);
#endif
    return r == 0 ? res : NULL;
}
static void rt_net_free_addrs(struct addrinfo* res) {
#ifdef _WIN32
    if (res) rt_p_freeaddrinfo(res);
#else
    if (res) freeaddrinfo(res);
#endif
}

static rt_sock_t rt_net_open_socket(const char* host, const char* port, int socktype, int passive, int do_bind, int do_listen, int do_connect, int backlog, const char* what) {
    if (!rt_net_init()) rt_die_msg("net: Winsock initialization failed (ws2_32.dll unavailable)");
    /* An empty host for a passive bind means all interfaces. Bind the IPv4
     * wildcard so IPv4 clients (127.0.0.1) always reach the socket; on Windows
     * an AF_UNSPEC passive lookup prefers the IPv6-only "::" wildcard. */
    const char* h = (host && host[0]) ? host : (passive ? "0.0.0.0" : "localhost");
    struct addrinfo* res = rt_net_resolve_addrs(h, port, socktype, passive);
    if (!res) {
        char msg[320];
        snprintf(msg, sizeof msg, "net: %s: cannot resolve host '%s' port '%s'", what, h ? h : "", port ? port : "");
        rt_die_msg(msg);
    }
    rt_sock_t out = RT_NO_SOCKET;
    int err = 0;
    for (struct addrinfo* ai = res; ai; ai = ai->ai_next) {
        rt_sock_t fd;
#ifdef _WIN32
        fd = rt_p_socket(ai->ai_family, ai->ai_socktype, ai->ai_protocol);
        if (fd == INVALID_SOCKET) { err = rt_net_last_err(); continue; }
#else
        fd = socket(ai->ai_family, ai->ai_socktype, ai->ai_protocol);
        if (fd < 0) { err = errno; continue; }
#endif
        int ok = 1;
        if (do_listen || (do_bind && socktype == SOCK_DGRAM)) {
            int one = 1;
#ifdef _WIN32
            rt_p_setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, (const char*)&one, sizeof one);
#else
            setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof one);
#endif
        }
        if (do_bind || do_listen) {
#ifdef _WIN32
            if (rt_p_bind(fd, ai->ai_addr, (int)ai->ai_addrlen) != 0) ok = 0;
#else
            if (bind(fd, ai->ai_addr, ai->ai_addrlen) != 0) ok = 0;
#endif
            if (!ok) err = rt_net_last_err();
        }
        if (ok && do_listen) {
#ifdef _WIN32
            if (rt_p_listen(fd, backlog) != 0) ok = 0;
#else
            if (listen(fd, backlog) != 0) ok = 0;
#endif
            if (!ok) err = rt_net_last_err();
        }
        if (ok && do_connect) {
#ifdef _WIN32
            if (rt_p_connect(fd, ai->ai_addr, (int)ai->ai_addrlen) != 0) ok = 0;
#else
            if (connect(fd, ai->ai_addr, ai->ai_addrlen) != 0) ok = 0;
#endif
            if (!ok) err = rt_net_last_err();
        }
        if (ok) { out = fd; break; }
        rt_net_closefd(fd);
    }
    rt_net_free_addrs(res);
    if (out == RT_NO_SOCKET) {
        char msg[256];
        snprintf(msg, sizeof msg, "net: %s failed (error %d)", what, err);
        rt_die_msg(msg);
    }
    return out;
}

static void rt_net_set_timeout_fd(rt_sock_t fd, int64_t ms) {
    if (ms < 0) ms = 0;
#ifdef _WIN32
    DWORD tv = (DWORD)ms;
    rt_p_setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, (const char*)&tv, sizeof tv);
    rt_p_setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, (const char*)&tv, sizeof tv);
#else
    struct timeval tv;
    tv.tv_sec = (time_t)(ms / 1000);
    tv.tv_usec = (long)((ms % 1000) * 1000);
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof tv);
#endif
}

static Val rt_net_tcp_listen(Val hostv, Val portv, int64_t backlog) {
    const char* host = rt_net_host_arg(hostv, "net.tcp_listen");
    char port[32];
    if (!rt_net_port_str(portv, port, sizeof port)) rt_die_msg("net.tcp_listen: invalid port");
    if (backlog <= 0) backlog = 16;
    if (backlog > 1024) backlog = 1024;
    rt_sock_t fd = rt_net_open_socket(host, port, SOCK_STREAM, 1, 1, 1, 0, (int)backlog, "tcp_listen");
    return rt_box_socket(rt_sock_new(fd, 1, 0));
}

static Val rt_net_tcp_accept(Val sv) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.tcp_accept: socket is closed");
    struct sockaddr_storage ss;
    memset(&ss, 0, sizeof ss);
    rt_sock_t fd;
#ifdef _WIN32
    int sl = (int)sizeof ss;
    fd = rt_p_accept(s->fd, (struct sockaddr*)&ss, &sl);
    if (fd == INVALID_SOCKET) {
        char m[128];
        snprintf(m, sizeof m, "net.tcp_accept failed (error %d)", rt_net_last_err());
        rt_die_msg(m);
    }
#else
    socklen_t sl = sizeof ss;
    fd = accept(s->fd, (struct sockaddr*)&ss, &sl);
    if (fd < 0) {
        char m[128];
        snprintf(m, sizeof m, "net.tcp_accept failed (error %d)", errno);
        rt_die_msg(m);
    }
#endif
    return rt_box_socket(rt_sock_new(fd, 0, 0));
}

static Val rt_net_tcp_connect(Val hostv, Val portv) {
    const char* host = rt_net_host_arg(hostv, "net.tcp_connect");
    char port[32];
    if (!rt_net_port_str(portv, port, sizeof port)) rt_die_msg("net.tcp_connect: invalid port");
    rt_sock_t fd = rt_net_open_socket(host, port, SOCK_STREAM, 0, 0, 0, 1, 0, "tcp_connect");
    return rt_box_socket(rt_sock_new(fd, 0, 0));
}

static Val rt_net_send(Val sv, Val data) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.send: socket is closed");
    Str* d = rt_val_fmt(data);
    size_t total = (size_t)d->len, sent = 0;
    while (sent < total) {
        size_t remain = total - sent;
        int chunk = (int)(remain > (1u << 20) ? (1u << 20) : remain);
        int n;
#ifdef _WIN32
        n = rt_p_send(s->fd, (const char*)d->data + sent, chunk, 0);
#else
        n = (int)send(s->fd, d->data + sent, (size_t)chunk, 0);
#endif
        if (n <= 0) {
            int err = rt_net_last_err();
            if (rt_net_is_timeout_err(err)) rt_die_msg("net.send: timeout");
            char m[128];
            snprintf(m, sizeof m, "net.send failed (error %d)", err);
            rt_die_msg(m);
        }
        sent += (size_t)n;
    }
    return rt_box_int((int64_t)sent);
}

static Val rt_net_recv(Val sv, int64_t maxlen) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.recv: socket is closed");
    if (maxlen <= 0) maxlen = 4096;
    if (maxlen > (64 << 20)) maxlen = (64 << 20);
    char* buf = (char*)malloc((size_t)maxlen);
    if (!buf) rt_die_msg("out of memory");
    int n;
#ifdef _WIN32
    n = rt_p_recv(s->fd, buf, (int)maxlen, 0);
#else
    n = (int)recv(s->fd, buf, (size_t)maxlen, 0);
#endif
    if (n < 0) {
        int err = rt_net_last_err();
        free(buf);
        if (rt_net_is_timeout_err(err)) rt_die_msg("net.recv: timeout");
        char m[128];
        snprintf(m, sizeof m, "net.recv failed (error %d)", err);
        rt_die_msg(m);
    }
    Str* r = rt_str_lit(buf, n);
    free(buf);
    return rt_box_str(r);
}

static Val rt_net_recv_exact(Val sv, int64_t want) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.recv_exact: socket is closed");
    if (want < 0) rt_die_msg("net.recv_exact: negative length");
    if (want > (64 << 20)) rt_die_msg("net.recv_exact: length too large");
    if (want == 0) return rt_box_str(rt_str_lit("", 0));
    char* buf = (char*)malloc((size_t)want);
    if (!buf) rt_die_msg("out of memory");
    int64_t got = 0;
    while (got < want) {
        int n;
#ifdef _WIN32
        n = rt_p_recv(s->fd, buf + got, (int)(want - got), 0);
#else
        n = (int)recv(s->fd, buf + got, (size_t)(want - got), 0);
#endif
        if (n < 0) {
            int err = rt_net_last_err();
            free(buf);
            if (rt_net_is_timeout_err(err)) rt_die_msg("net.recv_exact: timeout");
            char m[128];
            snprintf(m, sizeof m, "net.recv_exact failed (error %d)", err);
            rt_die_msg(m);
        }
        if (n == 0) { free(buf); return rt_nil(); }
        got += n;
    }
    Str* r = rt_str_lit(buf, want);
    free(buf);
    return rt_box_str(r);
}

static void rt_net_settimeout(Val sv, int64_t ms) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.settimeout: socket is closed");
    rt_net_set_timeout_fd(s->fd, ms);
}

static void rt_net_close(Val sv) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) return;
    rt_net_closefd(s->fd);
    s->closed = 1;
}

static Val rt_net_addr_table(struct sockaddr* sa) {
    char host[128] = "";
    int port = 0;
    if (sa->sa_family == AF_INET) {
        struct sockaddr_in* in = (struct sockaddr_in*)sa;
#ifdef _WIN32
        rt_p_inet_ntop(AF_INET, &in->sin_addr, host, sizeof host);
        port = rt_net_ntohs(in->sin_port);
#else
        inet_ntop(AF_INET, &in->sin_addr, host, sizeof host);
        port = ntohs(in->sin_port);
#endif
    } else if (sa->sa_family == AF_INET6) {
        struct sockaddr_in6* in6 = (struct sockaddr_in6*)sa;
#ifdef _WIN32
        rt_p_inet_ntop(AF_INET6, &in6->sin6_addr, host, sizeof host);
        port = rt_net_ntohs(in6->sin6_port);
#else
        inet_ntop(AF_INET6, &in6->sin6_addr, host, sizeof host);
        port = ntohs(in6->sin6_port);
#endif
    } else {
        return rt_nil();
    }
    Tbl* t = rt_tbl_new();
    rt_tbl_set(t, rt_box_str(rt_str_lit("host", 4)), rt_box_str(rt_str_lit(host, (int64_t)strlen(host))));
    rt_tbl_set(t, rt_box_str(rt_str_lit("port", 4)), rt_box_int(port));
    return rt_box_table(t);
}

static Val rt_net_address(Val sv, int peer) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg(peer ? "net.peer: socket is closed" : "net.address: socket is closed");
    struct sockaddr_storage ss;
    memset(&ss, 0, sizeof ss);
#ifdef _WIN32
    int sl = (int)sizeof ss;
    int r = peer ? rt_p_getpeername(s->fd, (struct sockaddr*)&ss, &sl) : rt_p_getsockname(s->fd, (struct sockaddr*)&ss, &sl);
#else
    socklen_t sl = sizeof ss;
    int r = peer ? getpeername(s->fd, (struct sockaddr*)&ss, &sl) : getsockname(s->fd, (struct sockaddr*)&ss, &sl);
#endif
    if (r != 0) {
        char m[128];
        snprintf(m, sizeof m, "%s failed (error %d)", peer ? "net.peer" : "net.address", rt_net_last_err());
        rt_die_msg(m);
    }
    return rt_net_addr_table((struct sockaddr*)&ss);
}

static Val rt_net_udp_bind(Val hostv, Val portv) {
    const char* host = rt_net_host_arg(hostv, "net.udp_bind");
    char port[32];
    if (!rt_net_port_str(portv, port, sizeof port)) rt_die_msg("net.udp_bind: invalid port");
    rt_sock_t fd = rt_net_open_socket(host, port, SOCK_DGRAM, 1, 1, 0, 0, 0, "udp_bind");
    return rt_box_socket(rt_sock_new(fd, 0, 1));
}

static Val rt_net_udp_connect(Val hostv, Val portv) {
    const char* host = rt_net_host_arg(hostv, "net.udp_connect");
    char port[32];
    if (!rt_net_port_str(portv, port, sizeof port)) rt_die_msg("net.udp_connect: invalid port");
    rt_sock_t fd = rt_net_open_socket(host, port, SOCK_DGRAM, 0, 0, 0, 1, 0, "udp_connect");
    return rt_box_socket(rt_sock_new(fd, 0, 1));
}

static Val rt_net_udp_sendto(Val sv, Val hostv, Val portv, Val data) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.udp_sendto: socket is closed");
    if (hostv.tag != T_STR || !hostv.u.s) rt_die_msg("net.udp_sendto expects a host string");
    char port[32];
    if (!rt_net_port_str(portv, port, sizeof port)) rt_die_msg("net.udp_sendto: invalid port");
    if (!rt_net_init()) rt_die_msg("net: Winsock initialization failed (ws2_32.dll unavailable)");
    Str* d = rt_val_fmt(data);
    struct addrinfo* res = rt_net_resolve_addrs((const char*)hostv.u.s->data, port, SOCK_DGRAM, 0);
    if (!res) {
        char m[320];
        snprintf(m, sizeof m, "net.udp_sendto: cannot resolve host '%s'", (const char*)hostv.u.s->data);
        rt_die_msg(m);
    }
    int sent = -1, err = 0;
    for (struct addrinfo* ai = res; ai; ai = ai->ai_next) {
#ifdef _WIN32
        int n = rt_p_sendto(s->fd, (const char*)d->data, (int)d->len, 0, ai->ai_addr, (int)ai->ai_addrlen);
#else
        int n = (int)sendto(s->fd, d->data, (size_t)d->len, 0, ai->ai_addr, ai->ai_addrlen);
#endif
        if (n >= 0) { sent = n; break; }
        err = rt_net_last_err();
    }
    rt_net_free_addrs(res);
    if (sent < 0) {
        char m[128];
        snprintf(m, sizeof m, "net.udp_sendto failed (error %d)", err);
        rt_die_msg(m);
    }
    return rt_box_int(sent);
}

static Val rt_net_udp_recvfrom(Val sv, int64_t maxlen) {
    RtNetSock* s = rt_sock_from(sv);
    if (s->closed) rt_die_msg("net.udp_recvfrom: socket is closed");
    if (maxlen <= 0) maxlen = 4096;
    if (maxlen > (64 << 20)) maxlen = (64 << 20);
    char* buf = (char*)malloc((size_t)maxlen);
    if (!buf) rt_die_msg("out of memory");
    struct sockaddr_storage ss;
    memset(&ss, 0, sizeof ss);
#ifdef _WIN32
    int sl = (int)sizeof ss;
    int n = rt_p_recvfrom(s->fd, buf, (int)maxlen, 0, (struct sockaddr*)&ss, &sl);
#else
    socklen_t sl = sizeof ss;
    int n = (int)recvfrom(s->fd, buf, (size_t)maxlen, 0, (struct sockaddr*)&ss, &sl);
#endif
    if (n < 0) {
        int err = rt_net_last_err();
        free(buf);
        if (rt_net_is_timeout_err(err)) rt_die_msg("net.udp_recvfrom: timeout");
        char m[128];
        snprintf(m, sizeof m, "net.udp_recvfrom failed (error %d)", err);
        rt_die_msg(m);
    }
    Tbl* t = rt_tbl_new();
    rt_tbl_set(t, rt_box_str(rt_str_lit("data", 4)), rt_box_str(rt_str_lit(buf, n)));
    free(buf);
    Val addr = rt_net_addr_table((struct sockaddr*)&ss);
    if (addr.tag == T_TABLE && addr.u.t) {
        rt_tbl_set(t, rt_box_str(rt_str_lit("host", 4)), rt_tbl_get(addr.u.t, rt_box_str(rt_str_lit("host", 4))));
        rt_tbl_set(t, rt_box_str(rt_str_lit("port", 4)), rt_tbl_get(addr.u.t, rt_box_str(rt_str_lit("port", 4))));
    }
    return rt_box_table(t);
}

static Val rt_net_resolve(Val hostv) {
    if (hostv.tag != T_STR || !hostv.u.s) rt_die_msg("net.resolve expects a host string");
    if (!rt_net_init()) rt_die_msg("net: Winsock initialization failed (ws2_32.dll unavailable)");
    struct addrinfo* res = rt_net_resolve_addrs((const char*)hostv.u.s->data, NULL, SOCK_STREAM, 0);
    if (!res) return rt_nil();
    char buf[128] = "";
    for (struct addrinfo* ai = res; ai && !buf[0]; ai = ai->ai_next) {
        if (ai->ai_family == AF_INET) {
#ifdef _WIN32
            rt_p_inet_ntop(AF_INET, &((struct sockaddr_in*)ai->ai_addr)->sin_addr, buf, sizeof buf);
#else
            inet_ntop(AF_INET, &((struct sockaddr_in*)ai->ai_addr)->sin_addr, buf, sizeof buf);
#endif
        }
    }
    for (struct addrinfo* ai = res; ai && !buf[0]; ai = ai->ai_next) {
        if (ai->ai_family == AF_INET6) {
#ifdef _WIN32
            rt_p_inet_ntop(AF_INET6, &((struct sockaddr_in6*)ai->ai_addr)->sin6_addr, buf, sizeof buf);
#else
            inet_ntop(AF_INET6, &((struct sockaddr_in6*)ai->ai_addr)->sin6_addr, buf, sizeof buf);
#endif
        }
    }
    rt_net_free_addrs(res);
    if (!buf[0]) return rt_nil();
    return rt_box_str(rt_str_lit(buf, (int64_t)strlen(buf)));
}

/* ---------------- minimal HTTP/1.1 client ---------------- */
static int rt_http_contains_ci(const unsigned char* hay, size_t n, const char* needle) {
    size_t m = strlen(needle);
    if (m == 0) return 1;
    if (n < m) return 0;
    for (size_t i = 0; i + m <= n; i++) {
        size_t k = 0;
        while (k < m && tolower((unsigned char)hay[i + k]) == tolower((unsigned char)needle[k])) k++;
        if (k == m) return 1;
    }
    return 0;
}
static int rt_http_token_char(unsigned char c) {
    return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
           c == '!' || c == '#' || c == '$' || c == '%' || c == '&' || c == '\'' ||
           c == '*' || c == '+' || c == '-' || c == '.' || c == '^' || c == '_' ||
           c == 96 || c == '|' || c == '~';
}
static int rt_http_header_value_ok(const unsigned char* p, size_t n) {
    for (size_t i = 0; i < n; i++) {
        unsigned char c = p[i];
        if (c == '\r' || c == '\n' || c == 0 || c == 0x7F) return 0;
        if (c < 0x20 && c != '\t') return 0;
    }
    return 1;
}
static Str* rt_http_dechunk(const unsigned char* p, size_t n) {
    char* out = NULL; size_t len = 0, cap = 0;
    size_t i = 0;
    while (i < n) {
        size_t sz = 0; int digits = 0;
        while (i < n) {
            unsigned char c = p[i];
            int v;
            if (c >= '0' && c <= '9') v = c - '0';
            else if (c >= 'a' && c <= 'f') v = c - 'a' + 10;
            else if (c >= 'A' && c <= 'F') v = c - 'A' + 10;
            else break;
            if (sz > (64u << 20)) { free(out); rt_die_msg("http: chunked body too large"); }
            sz = sz * 16 + (size_t)v; digits++; i++;
        }
        if (!digits) {
            free(out);
            rt_die_msg("http: malformed chunked response body");
        }
        while (i < n && p[i] != '\n') i++;
        if (i >= n) {
            free(out);
            rt_die_msg("http: truncated chunked response body");
        }
        i++;
        if (sz == 0) break;
        if (sz > (64u << 20) || i + sz > n) {
            free(out);
            rt_die_msg("http: truncated chunked response body");
        }
        rt_sb_append(&out, &len, &cap, (const char*)p + i, sz);
        i += sz;
        if (i < n && p[i] == '\r') i++;
        if (i < n && p[i] == '\n') i++;
        else {
            free(out);
            rt_die_msg("http: malformed chunked response body");
        }
    }
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return r;
}

static Val rt_http_request(Val methodv, Val urlv, Val bodyv, Val headersv, Val timeoutv) {
    if (methodv.tag != T_STR || urlv.tag != T_STR) rt_die_msg("http: method and URL must be strings");
    Str* method = methodv.u.s;
    Str* url = urlv.u.s;
    if (!method || !url) rt_die_msg("http: method and URL must be strings");
    if (method->len == 0 || method->len > 32) rt_die_msg("http: invalid method");
    for (int64_t i = 0; i < method->len; i++)
        if (!rt_http_token_char(method->data[i])) rt_die_msg("http: invalid method");
    int64_t timeout_ms = 0;
    if (timeoutv.tag == T_INT) timeout_ms = timeoutv.u.i;
    else if (timeoutv.tag == T_FLOAT) timeout_ms = (int64_t)timeoutv.u.f;
    if (url->len < 7 || memcmp(url->data, "http://", 7) != 0) {
        if (url->len >= 8 && memcmp(url->data, "https://", 8) == 0) rt_die_msg("http: https is not supported (no TLS support)");
        rt_die_msg("http: URL must start with http://");
    }
    /* Reject control bytes and whitespace anywhere in the URL so raw CR/LF
     * (or SP/TAB) cannot inject request lines or headers. */
    for (int64_t i = 0; i < url->len; i++) {
        unsigned char c = url->data[i];
        if (c <= 0x20 || c == 0x7F) rt_die_msg("http: invalid URL (control character or space)");
    }
    const unsigned char* p = url->data + 7;
    const unsigned char* end = url->data + url->len;
    const unsigned char* auth_end = p;
    while (auth_end < end && *auth_end != '/' && *auth_end != '?' && *auth_end != '#') auth_end++;
    char host[256];
    char port[16];
    const unsigned char* colon = NULL;
    int ipv6_host = 0;
    if (p < auth_end && *p == '[') {
        ipv6_host = 1;
        const unsigned char* rb = p + 1;
        while (rb < auth_end && *rb != ']') rb++;
        if (rb >= auth_end) rt_die_msg("http: invalid IPv6 URL");
        size_t hl = (size_t)(rb - (p + 1));
        if (hl == 0 || hl >= sizeof host) rt_die_msg("http: invalid host in URL");
        memcpy(host, p + 1, hl); host[hl] = 0;
        if (rb + 1 < auth_end) {
            if (rb[1] == ':') colon = rb + 1;
            else rt_die_msg("http: invalid IPv6 URL");
        }
    } else {
        for (const unsigned char* q = p; q < auth_end; q++) { if (*q == ':') { colon = q; break; } }
        const unsigned char* he = colon ? colon : auth_end;
        size_t hl = (size_t)(he - p);
        if (hl == 0) rt_die_msg("http: missing host in URL");
        if (hl >= sizeof host) rt_die_msg("http: host name too long");
        memcpy(host, p, hl); host[hl] = 0;
    }
    if (colon) {
        size_t pl = (size_t)(auth_end - (colon + 1));
        if (pl == 0 || pl >= sizeof port) rt_die_msg("http: invalid port in URL");
        for (size_t k = 0; k < pl; k++) {
            if (colon[1 + k] < '0' || colon[1 + k] > '9') rt_die_msg("http: invalid port in URL");
            port[k] = (char)colon[1 + k];
        }
        port[pl] = 0;
        long pv = strtol(port, NULL, 10);
        if (pv < 1 || pv > 65535) rt_die_msg("http: invalid port in URL");
    } else {
        strcpy(port, "80");
    }
    char path[2048];
    if (auth_end >= end) {
        strcpy(path, "/");
    } else {
        const unsigned char* he = auth_end;
        while (he < end && *he != '#') he++;
        size_t pl = (size_t)(he - auth_end);
        if (pl == 0) {
            strcpy(path, "/");
        } else if (auth_end[0] != '/') {
            /* Query/fragment directly after the authority: origin-form target
             * must start with '/', e.g. "/?x=1". */
            if (pl + 1 >= sizeof path) rt_die_msg("http: URL path too long");
            path[0] = '/';
            memcpy(path + 1, auth_end, pl);
            path[pl + 1] = 0;
        } else {
            if (pl >= sizeof path) rt_die_msg("http: URL path too long");
            memcpy(path, auth_end, pl); path[pl] = 0;
        }
    }
    Str* body = (bodyv.tag == T_NIL) ? NULL : rt_val_fmt(bodyv);
    char* req = NULL; size_t rlen = 0, rcap = 0;
    rt_sb_append(&req, &rlen, &rcap, (const char*)method->data, (size_t)method->len);
    rt_sb_append(&req, &rlen, &rcap, " ", 1);
    rt_sb_append(&req, &rlen, &rcap, path, strlen(path));
    rt_sb_append(&req, &rlen, &rcap, " HTTP/1.1\r\nHost: ", sizeof(" HTTP/1.1\r\nHost: ") - 1);
    if (ipv6_host || strchr(host, ':')) {
        rt_sb_append(&req, &rlen, &rcap, "[", 1);
        rt_sb_append(&req, &rlen, &rcap, host, strlen(host));
        rt_sb_append(&req, &rlen, &rcap, "]", 1);
    } else {
        rt_sb_append(&req, &rlen, &rcap, host, strlen(host));
    }
    if (strcmp(port, "80") != 0) {
        rt_sb_append(&req, &rlen, &rcap, ":", 1);
        rt_sb_append(&req, &rlen, &rcap, port, strlen(port));
    }
    rt_sb_append(&req, &rlen, &rcap, "\r\nUser-Agent: lu-http/1.0\r\nAccept: */*\r\nConnection: close\r\n", sizeof("\r\nUser-Agent: lu-http/1.0\r\nAccept: */*\r\nConnection: close\r\n") - 1);
    int saw_ct = 0;
    if (headersv.tag != T_NIL && headersv.tag != T_TABLE) rt_die_msg("http: headers must be a table");
    if (headersv.tag == T_TABLE && headersv.u.t) {
        Tbl* ht = headersv.u.t;
        for (int64_t i = 0; i < ht->hcap; i++) {
            Val k = ht->hash[i].key, v = ht->hash[i].val;
            if (k.tag == T_NIL || k.tag == T_DEAD || v.tag == T_NIL) continue;
            if (k.tag != T_STR || !k.u.s) { free(req); rt_die_msg("http: header names must be strings"); }
            Str* ks = k.u.s;
            if (ks->len == 0) { free(req); rt_die_msg("http: invalid header name"); }
            for (int64_t q = 0; q < ks->len; q++)
                if (!rt_http_token_char(ks->data[q])) { free(req); rt_die_msg("http: invalid header name"); }
            Str* vs = rt_val_fmt(v);
            if (!rt_http_header_value_ok(vs->data, (size_t)vs->len)) { free(req); rt_die_msg("http: invalid header value"); }
            if (ks->len == 12 && rt_http_contains_ci(ks->data, (size_t)ks->len, "content-type")) saw_ct = 1;
            rt_sb_append(&req, &rlen, &rcap, (const char*)ks->data, (size_t)ks->len);
            rt_sb_append(&req, &rlen, &rcap, ": ", 2);
            rt_sb_append(&req, &rlen, &rcap, (const char*)vs->data, (size_t)vs->len);
            rt_sb_append(&req, &rlen, &rcap, "\r\n", 2);
        }
    }
    if (body) {
        if (!saw_ct) rt_sb_append(&req, &rlen, &rcap, "Content-Type: text/plain; charset=utf-8\r\n", sizeof("Content-Type: text/plain; charset=utf-8\r\n") - 1);
        char lb[64];
        int ln = snprintf(lb, sizeof lb, "Content-Length: %lld\r\n", (long long)body->len);
        rt_sb_append(&req, &rlen, &rcap, lb, (size_t)ln);
    }
    rt_sb_append(&req, &rlen, &rcap, "\r\n", 2);
    if (body && body->len) rt_sb_append(&req, &rlen, &rcap, (const char*)body->data, (size_t)body->len);
    rt_sock_t fd = rt_net_open_socket(host, port, SOCK_STREAM, 0, 0, 0, 1, 0, "http connect");
    if (timeout_ms > 0) rt_net_set_timeout_fd(fd, timeout_ms);
    size_t sent = 0;
    while (sent < rlen) {
        int chunk = (int)((rlen - sent) > (1u << 20) ? (1u << 20) : (rlen - sent));
#ifdef _WIN32
        int n = rt_p_send(fd, req + sent, chunk, 0);
#else
        int n = (int)send(fd, req + sent, (size_t)chunk, 0);
#endif
        if (n <= 0) {
            int err = rt_net_last_err();
            free(req);
            rt_net_closefd(fd);
            if (rt_net_is_timeout_err(err)) rt_die_msg("http: request timed out");
            char m[128];
            snprintf(m, sizeof m, "http: send failed (error %d)", err);
            rt_die_msg(m);
        }
        sent += (size_t)n;
    }
    free(req);
    /* Read the entire response until EOF/error. All cleanup happens once,
     * after the loop, so a connection reset cannot double free/close. */
    char* resp = NULL; size_t resp_len = 0, resp_cap = 0;
    char buf[8192];
    char recv_msg[160];
    recv_msg[0] = 0;
    for (;;) {
        int n;
#ifdef _WIN32
        n = rt_p_recv(fd, buf, (int)sizeof buf, 0);
#else
        n = (int)recv(fd, buf, sizeof buf, 0);
#endif
        if (n == 0) break;
        if (n < 0) {
            int err = rt_net_last_err();
            if (rt_net_is_timeout_err(err)) snprintf(recv_msg, sizeof recv_msg, "http: response timed out");
            else if (rt_net_is_conn_closed_err(err)) snprintf(recv_msg, sizeof recv_msg, "http: connection reset (error %d)", err);
            else snprintf(recv_msg, sizeof recv_msg, "http: recv failed (error %d)", err);
            break;
        }
        if (resp_len + (size_t)n > (64u << 20)) { rt_net_closefd(fd); free(resp); rt_die_msg("http: response too large"); }
        if (resp_len + (size_t)n + 1 > resp_cap) {
            size_t nc = resp_cap ? resp_cap * 2 : 4096;
            while (nc < resp_len + (size_t)n + 1) nc *= 2;
            char* grown = (char*)realloc(resp, nc);
            if (!grown) { rt_net_closefd(fd); free(resp); rt_die_msg("out of memory"); }
            resp = grown;
            resp_cap = nc;
        }
        memcpy(resp + resp_len, buf, (size_t)n);
        resp_len += (size_t)n;
    }
    rt_net_closefd(fd);
    if (recv_msg[0]) { free(resp); rt_die_msg(recv_msg); }
    if (!resp) rt_die_msg("http: empty response");
    /* find end of headers */
    size_t hdr_end = 0, body_start = 0;
    for (size_t i = 0; i + 3 < resp_len; i++) {
        if (resp[i] == '\r' && resp[i + 1] == '\n' && resp[i + 2] == '\r' && resp[i + 3] == '\n') { hdr_end = i; body_start = i + 4; break; }
    }
    if (!body_start) {
        for (size_t i = 0; i + 1 < resp_len; i++) {
            if (resp[i] == '\n' && resp[i + 1] == '\n') { hdr_end = i; body_start = i + 2; break; }
        }
    }
    if (!body_start) { free(resp); rt_die_msg("http: malformed response (no header terminator)"); }
    /* status line */
    if (resp_len < 12 || memcmp(resp, "HTTP/", 5) != 0) { free(resp); rt_die_msg("http: malformed response status line"); }
    size_t sp = 0;
    while (sp < hdr_end && resp[sp] != ' ') sp++;
    while (sp < hdr_end && resp[sp] == ' ') sp++;
    int status = 0, sd = 0;
    while (sp < hdr_end && resp[sp] >= '0' && resp[sp] <= '9' && sd < 3) { status = status * 10 + (resp[sp] - '0'); sp++; sd++; }
    if (sd != 3) { free(resp); rt_die_msg("http: malformed response status code"); }
    Tbl* hdrs = rt_tbl_new();
    int chunked = 0;
    int64_t content_length = -1;
    /* parse header lines after the status line */
    size_t line = 0;
    while (line < hdr_end && resp[line] != '\n') line++;
    if (line < hdr_end) line++;
    while (line < hdr_end) {
        size_t le = line;
        while (le < hdr_end && resp[le] != '\n') le++;
        size_t e = le;
        while (e > line && resp[e - 1] == '\r') e--;
        if (e > line) {
            size_t c = line;
            while (c < e && resp[c] != ':') c++;
            if (c < e) {
                size_t klen = c - line;
                while (klen > 0 && (resp[line + klen - 1] == ' ' || resp[line + klen - 1] == '\t')) klen--;
                size_t vs = c + 1;
                while (vs < e && (resp[vs] == ' ' || resp[vs] == '\t')) vs++;
                size_t vlen = e - vs;
                char key[128];
                size_t kl = klen < sizeof key - 1 ? klen : sizeof key - 1;
                for (size_t q = 0; q < kl; q++) key[q] = (char)tolower((unsigned char)resp[line + q]);
                key[kl] = 0;
                if (strcmp(key, "transfer-encoding") == 0 && rt_http_contains_ci((const unsigned char*)resp + vs, vlen, "chunked")) chunked = 1;
                if (strcmp(key, "content-length") == 0) {
                    char lb[32];
                    size_t cl = vlen < sizeof lb - 1 ? vlen : sizeof lb - 1;
                    memcpy(lb, resp + vs, cl); lb[cl] = 0;
                    content_length = strtoll(lb, NULL, 10);
                }
                rt_tbl_set(hdrs, rt_box_str(rt_str_lit(key, (int64_t)strlen(key))), rt_box_str(rt_str_lit(resp + vs, (int64_t)vlen)));
            }
        }
        line = le + 1;
    }
    Str* rbody;
    if (chunked) {
        rbody = rt_http_dechunk((const unsigned char*)resp + body_start, resp_len - body_start);
    } else {
        size_t blen = resp_len - body_start;
        if (content_length >= 0 && (size_t)content_length < blen) blen = (size_t)content_length;
        rbody = rt_str_lit(resp + body_start, (int64_t)blen);
    }
    free(resp);
    Tbl* res = rt_tbl_new();
    rt_tbl_set(res, rt_box_str(rt_str_lit("status", 6)), rt_box_int(status));
    rt_tbl_set(res, rt_box_str(rt_str_lit("body", 4)), rt_box_str(rbody));
    rt_tbl_set(res, rt_box_str(rt_str_lit("headers", 7)), rt_box_table(hdrs));
    return rt_box_table(res);
}
static Val rt_http_get(Val url, Val timeout) {
    Val m = rt_box_str(rt_str_lit("GET", 3));
    return rt_http_request(m, url, rt_nil(), rt_nil(), timeout);
}
static Val rt_http_post(Val url, Val body, Val ctype, Val timeout) {
    Val m = rt_box_str(rt_str_lit("POST", 4));
    Tbl* h = NULL;
    if (ctype.tag == T_STR) {
        h = rt_tbl_new();
        rt_tbl_set(h, rt_box_str(rt_str_lit("Content-Type", 12)), ctype);
    }
    return rt_http_request(m, url, body, h ? rt_box_table(h) : rt_nil(), timeout);
}
`
