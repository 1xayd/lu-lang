package codegen

// stdlibRTJson implements json.encode / json.encode_pretty / json.decode.
const stdlibRTJson = `
/* ---------------- JSON ---------------- */
static void rt_json_enc_val(char** out, size_t* len, size_t* cap, Val v, int pretty, int indent, int step, Tbl** stack, int depth);

static void rt_json_raw(char** out, size_t* len, size_t* cap, const char* s) {
    rt_sb_append(out, len, cap, s, strlen(s));
}

static void rt_json_indent(char** out, size_t* len, size_t* cap, int n) {
    for (int i = 0; i < n; i++) rt_sb_append(out, len, cap, " ", 1);
}

static void rt_json_encode_string(char** out, size_t* len, size_t* cap, Str* s) {
    rt_sb_append(out, len, cap, "\"", 1);
    for (int64_t i = 0; i < s->len; i++) {
        unsigned char c = s->data[i];
        switch (c) {
        case '"': rt_sb_append(out, len, cap, "\\\"", 2); break;
        case '\\': rt_sb_append(out, len, cap, "\\\\", 2); break;
        case '\b': rt_sb_append(out, len, cap, "\\b", 2); break;
        case '\f': rt_sb_append(out, len, cap, "\\f", 2); break;
        case '\n': rt_sb_append(out, len, cap, "\\n", 2); break;
        case '\r': rt_sb_append(out, len, cap, "\\r", 2); break;
        case '\t': rt_sb_append(out, len, cap, "\\t", 2); break;
        default:
            if (c < 0x20) {
                char tmp[8];
                snprintf(tmp, sizeof tmp, "\\u%04x", (unsigned)c);
                rt_sb_append(out, len, cap, tmp, 6);
            } else {
                rt_sb_append(out, len, cap, (const char*)&c, 1);
            }
        }
    }
    rt_sb_append(out, len, cap, "\"", 1);
}

static void rt_json_encode_float(char** out, size_t* len, size_t* cap, double d) {
    if (isnan(d) || isinf(d)) rt_die_msg("json.encode: cannot encode NaN or Infinity");
    char buf[64];
    int n = snprintf(buf, sizeof buf, "%.15g", d);
    double back = strtod(buf, NULL);
    if (back != d) n = snprintf(buf, sizeof buf, "%.17g", d);
    if (!strpbrk(buf, ".eE")) {
        buf[n++] = '.';
        buf[n++] = '0';
        buf[n] = 0;
    }
    rt_sb_append(out, len, cap, buf, (size_t)n);
}

typedef struct RtJsonKey { char* key; int64_t klen; int64_t rank; Val val; } RtJsonKey;

static int rt_json_key_cmp(const void* pa, const void* pb) {
    const RtJsonKey* a = (const RtJsonKey*)pa;
    const RtJsonKey* b = (const RtJsonKey*)pb;
    int64_t n = a->klen < b->klen ? a->klen : b->klen;
    int c = n ? memcmp(a->key, b->key, (size_t)n) : 0;
    if (c) return c;
    if (a->klen < b->klen) return -1;
    if (a->klen > b->klen) return 1;
    return (a->rank > b->rank) - (a->rank < b->rank);
}

static char* rt_json_memdup(const char* p, int64_t n) {
    char* r = (char*)malloc((size_t)n + 1);
    if (!r) rt_die_msg("out of memory");
    if (n) memcpy(r, p, (size_t)n);
    r[n] = 0;
    return r;
}

static void rt_json_enc_tbl(char** out, size_t* len, size_t* cap, Tbl* t, int pretty, int indent, int step, Tbl** stack, int depth) {
    if (depth >= 256) rt_die_msg("json.encode: maximum nesting depth exceeded");
    for (int i = 0; i < depth; i++) if (stack[i] == t) rt_die_msg("json.encode: cannot encode cyclic table");
    stack[depth] = t;
    int is_array = (t->arrlen > 0 && t->hcount == 0);
    if (t->arrlen == 0 && t->hcount == 0 && t->proto == NULL) {
        /* Empty table encodes as an empty object. */
        rt_sb_append(out, len, cap, "{}", 2);
        return;
    }
    if (is_array) {
        rt_sb_append(out, len, cap, "[", 1);
        for (int64_t i = 0; i < t->arrlen; i++) {
            if (i) rt_sb_append(out, len, cap, ",", 1);
            if (pretty) { rt_sb_append(out, len, cap, "\n", 1); rt_json_indent(out, len, cap, indent + step); }
            rt_json_enc_val(out, len, cap, rt_tbl_arr_get(t, i), pretty, indent + step, step, stack, depth + 1);
        }
        if (pretty && t->arrlen > 0) { rt_sb_append(out, len, cap, "\n", 1); rt_json_indent(out, len, cap, indent); }
        rt_sb_append(out, len, cap, "]", 1);
        return;
    }
    int64_t maxkeys = t->arrlen + t->hcount + 1;
    RtJsonKey* keys = (RtJsonKey*)malloc((size_t)maxkeys * sizeof(RtJsonKey));
    if (!keys) rt_die_msg("out of memory");
    int64_t nk = 0;
    for (int64_t i = 0; i < t->arrlen; i++) {
        Val v = rt_tbl_arr_get(t, i);
        if (v.tag == T_NIL) continue;
        char nb[32];
        int nl = snprintf(nb, sizeof nb, "%lld", (long long)(i + 1));
        keys[nk].key = rt_json_memdup(nb, nl);
        keys[nk].klen = nl;
        keys[nk].rank = 0;
        keys[nk].val = v;
        nk++;
    }
    if (t->hcap) {
        for (int64_t i = 0; i < t->hcap; i++) {
            Val k = t->hash[i].key;
            Val v = t->hash[i].val;
            if (k.tag == T_NIL || k.tag == T_DEAD || v.tag == T_NIL) continue;
            if (k.tag == T_STR && k.u.s) {
                keys[nk].key = rt_json_memdup((const char*)k.u.s->data, k.u.s->len);
                keys[nk].klen = k.u.s->len;
            } else if (k.tag == T_INT || k.tag == T_FLOAT || k.tag == T_BOOL) {
                Str* ks = rt_val_fmt(k);
                keys[nk].key = rt_json_memdup((const char*)ks->data, ks->len);
                keys[nk].klen = ks->len;
            } else {
                for (int64_t j = 0; j < nk; j++) free(keys[j].key);
                free(keys);
                rt_die_msg("json.encode: object keys must be strings or numbers");
            }
            keys[nk].rank = 1;
            keys[nk].val = v;
            nk++;
        }
    }
    qsort(keys, (size_t)nk, sizeof(RtJsonKey), rt_json_key_cmp);
    /* An array index ("1") and a string key ("1") can serialize identically;
     * JSON objects must not contain duplicate keys. */
    for (int64_t i = 1; i < nk; i++) {
        if (keys[i].klen == keys[i - 1].klen && keys[i].klen > 0 &&
            memcmp(keys[i].key, keys[i - 1].key, (size_t)keys[i].klen) == 0) {
            for (int64_t j = 0; j < nk; j++) free(keys[j].key);
            free(keys);
            rt_die_msg("json.encode: duplicate object key");
        }
    }
    rt_sb_append(out, len, cap, "{", 1);
    for (int64_t i = 0; i < nk; i++) {
        if (i) rt_sb_append(out, len, cap, ",", 1);
        if (pretty) { rt_sb_append(out, len, cap, "\n", 1); rt_json_indent(out, len, cap, indent + step); }
        rt_json_encode_string(out, len, cap, rt_str_lit(keys[i].key, keys[i].klen));
        rt_sb_append(out, len, cap, pretty ? ": " : ":", pretty ? 2 : 1);
        rt_json_enc_val(out, len, cap, keys[i].val, pretty, indent + step, step, stack, depth + 1);
        free(keys[i].key);
    }
    free(keys);
    if (pretty && nk > 0) { rt_sb_append(out, len, cap, "\n", 1); rt_json_indent(out, len, cap, indent); }
    rt_sb_append(out, len, cap, "}", 1);
}

static void rt_json_enc_val(char** out, size_t* len, size_t* cap, Val v, int pretty, int indent, int step, Tbl** stack, int depth) {
    switch (v.tag) {
    case T_NIL: rt_sb_append(out, len, cap, "null", 4); break;
    case T_BOOL: if (v.u.b) rt_sb_append(out, len, cap, "true", 4); else rt_sb_append(out, len, cap, "false", 5); break;
    case T_INT: {
        char nb[32];
        int n = snprintf(nb, sizeof nb, "%lld", (long long)v.u.i);
        rt_sb_append(out, len, cap, nb, (size_t)n);
        break;
    }
    case T_FLOAT: rt_json_encode_float(out, len, cap, v.u.f); break;
    case T_STR: if (v.u.s) rt_json_encode_string(out, len, cap, v.u.s); else rt_sb_append(out, len, cap, "null", 4); break;
    case T_TABLE: rt_json_enc_tbl(out, len, cap, v.u.t, pretty, indent, step, stack, depth); break;
    default: rt_die_msg("json.encode: unsupported value type");
    }
}

static Val rt_json_encode(Val v, int pretty, int64_t indent_step) {
    if (indent_step < 0) indent_step = 0;
    if (indent_step > 16) indent_step = 16;
    char* out = NULL; size_t len = 0, cap = 0;
    Tbl* stack[256];
    rt_json_enc_val(&out, &len, &cap, v, pretty, 0, (int)indent_step, stack, 0);
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return rt_box_str(r);
}

/* ---- decoder ---- */
typedef struct RtJsonDec { const unsigned char* s; int64_t len, pos, depth; } RtJsonDec;

static void rt_json_dec_err(RtJsonDec* d, const char* what) {
    char buf[256];
    snprintf(buf, sizeof buf, "json.decode: %s at position %lld", what, (long long)d->pos);
    rt_die_msg(buf);
}

static void rt_json_skip_ws(RtJsonDec* d) {
    while (d->pos < d->len) {
        unsigned char c = d->s[d->pos];
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r') d->pos++;
        else break;
    }
}

static Val rt_json_dec_value(RtJsonDec* d);

static int rt_json_hex4(RtJsonDec* d, int32_t* out) {
    if (d->pos + 4 > d->len) rt_json_dec_err(d, "truncated \\u escape");
    int32_t v = 0;
    for (int i = 0; i < 4; i++) {
        unsigned char c = d->s[d->pos + i];
        v <<= 4;
        if (c >= '0' && c <= '9') v |= c - '0';
        else if (c >= 'a' && c <= 'f') v |= c - 'a' + 10;
        else if (c >= 'A' && c <= 'F') v |= c - 'A' + 10;
        else rt_json_dec_err(d, "invalid \\u escape");
    }
    d->pos += 4;
    *out = v;
    return 1;
}

static Val rt_json_dec_string(RtJsonDec* d) {
    /* d->pos is at the opening quote */
    d->pos++;
    char* out = NULL; size_t len = 0, cap = 0;
    while (d->pos < d->len) {
        unsigned char c = d->s[d->pos++];
        if (c == '"') {
            Str* r = rt_str_lit(out ? out : "", (int64_t)len);
            free(out);
            return rt_box_str(r);
        }
        if (c < 0x20) { free(out); d->pos--; rt_json_dec_err(d, "control character in string"); }
        if (c != '\\') { rt_sb_append(&out, &len, &cap, (const char*)&c, 1); continue; }
        if (d->pos >= d->len) { free(out); rt_json_dec_err(d, "unterminated escape"); }
        unsigned char e = d->s[d->pos++];
        switch (e) {
        case '"': rt_sb_append(&out, &len, &cap, "\"", 1); break;
        case '\\': rt_sb_append(&out, &len, &cap, "\\", 1); break;
        case '/': rt_sb_append(&out, &len, &cap, "/", 1); break;
        case 'b': rt_sb_append(&out, &len, &cap, "\b", 1); break;
        case 'f': rt_sb_append(&out, &len, &cap, "\f", 1); break;
        case 'n': rt_sb_append(&out, &len, &cap, "\n", 1); break;
        case 'r': rt_sb_append(&out, &len, &cap, "\r", 1); break;
        case 't': rt_sb_append(&out, &len, &cap, "\t", 1); break;
        case 'u': {
            int32_t cp;
            rt_json_hex4(d, &cp);
            if (cp >= 0xD800 && cp <= 0xDBFF) {
                if (d->pos + 2 <= d->len && d->s[d->pos] == '\\' && d->s[d->pos + 1] == 'u') {
                    d->pos += 2;
                    int32_t lo;
                    rt_json_hex4(d, &lo);
                    if (lo < 0xDC00 || lo > 0xDFFF) { free(out); rt_json_dec_err(d, "invalid surrogate pair"); }
                    cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                } else { free(out); rt_json_dec_err(d, "unpaired high surrogate"); }
            } else if (cp >= 0xDC00 && cp <= 0xDFFF) {
                free(out); rt_json_dec_err(d, "unpaired low surrogate");
            }
            unsigned char ub[4];
            int un = rt_u8_encode(cp, ub);
            rt_sb_append(&out, &len, &cap, (const char*)ub, (size_t)un);
            break;
        }
        default:
            free(out);
            d->pos--;
            rt_json_dec_err(d, "invalid escape sequence");
        }
    }
    free(out);
    rt_json_dec_err(d, "unterminated string");
    return rt_nil();
}

static Val rt_json_dec_number(RtJsonDec* d) {
    int64_t start = d->pos;
    int is_float = 0;
    if (d->pos < d->len && d->s[d->pos] == '-') d->pos++;
    if (d->pos >= d->len || !isdigit(d->s[d->pos])) { d->pos = start; rt_json_dec_err(d, "invalid number"); }
    if (d->s[d->pos] == '0') {
        d->pos++;
        if (d->pos < d->len && isdigit(d->s[d->pos])) { rt_json_dec_err(d, "leading zeros are not allowed"); }
    } else {
        while (d->pos < d->len && isdigit(d->s[d->pos])) d->pos++;
    }
    if (d->pos < d->len && d->s[d->pos] == '.') {
        is_float = 1;
        d->pos++;
        if (d->pos >= d->len || !isdigit(d->s[d->pos])) rt_json_dec_err(d, "invalid number");
        while (d->pos < d->len && isdigit(d->s[d->pos])) d->pos++;
    }
    if (d->pos < d->len && (d->s[d->pos] == 'e' || d->s[d->pos] == 'E')) {
        is_float = 1;
        d->pos++;
        if (d->pos < d->len && (d->s[d->pos] == '+' || d->s[d->pos] == '-')) d->pos++;
        if (d->pos >= d->len || !isdigit(d->s[d->pos])) rt_json_dec_err(d, "invalid number");
        while (d->pos < d->len && isdigit(d->s[d->pos])) d->pos++;
    }
    int64_t n = d->pos - start;
    char stackbuf[64];
    char* buf = stackbuf;
    if (n >= (int64_t)sizeof stackbuf) {
        buf = (char*)malloc((size_t)n + 1);
        if (!buf) rt_die_msg("out of memory");
    }
    memcpy(buf, d->s + start, (size_t)n);
    buf[n] = 0;
    Val res = rt_nil();
    if (!is_float) {
        errno = 0;
        char* end = NULL;
        long long iv = strtoll(buf, &end, 10);
        if (errno == ERANGE) {
            is_float = 1;
        } else {
            res = rt_box_int((int64_t)iv);
        }
    }
    if (is_float) {
        errno = 0;
        double dv = strtod(buf, NULL);
        if (isnan(dv) || isinf(dv)) {
            if (buf != stackbuf) free(buf);
            rt_json_dec_err(d, "number out of range");
        }
        res = rt_box_float(dv);
    }
    if (buf != stackbuf) free(buf);
    return res;
}

static Val rt_json_dec_array(RtJsonDec* d) {
    d->pos++;
    d->depth++;
    if (d->depth > 256) rt_json_dec_err(d, "maximum nesting depth exceeded");
    Tbl* t = rt_tbl_new();
    rt_json_skip_ws(d);
    if (d->pos < d->len && d->s[d->pos] == ']') { d->pos++; d->depth--; return rt_box_table(t); }
    int64_t idx = 1;
    for (;;) {
        rt_json_skip_ws(d);
        if (d->pos >= d->len) rt_json_dec_err(d, "unterminated array");
        Val v = rt_json_dec_value(d);
        rt_tbl_set_i(t, idx++, v);
        rt_json_skip_ws(d);
        if (d->pos >= d->len) rt_json_dec_err(d, "unterminated array");
        if (d->s[d->pos] == ',') { d->pos++; continue; }
        if (d->s[d->pos] == ']') { d->pos++; break; }
        rt_json_dec_err(d, "expected ',' or ']'");
    }
    d->depth--;
    return rt_box_table(t);
}

static Val rt_json_dec_object(RtJsonDec* d) {
    d->pos++;
    d->depth++;
    if (d->depth > 256) rt_json_dec_err(d, "maximum nesting depth exceeded");
    Tbl* t = rt_tbl_new();
    rt_json_skip_ws(d);
    if (d->pos < d->len && d->s[d->pos] == '}') { d->pos++; d->depth--; return rt_box_table(t); }
    for (;;) {
        rt_json_skip_ws(d);
        if (d->pos >= d->len) rt_json_dec_err(d, "unterminated object");
        if (d->s[d->pos] != '"') rt_json_dec_err(d, "expected string key");
        Val key = rt_json_dec_string(d);
        rt_json_skip_ws(d);
        if (d->pos >= d->len || d->s[d->pos] != ':') rt_json_dec_err(d, "expected ':'");
        d->pos++;
        rt_json_skip_ws(d);
        if (d->pos >= d->len) rt_json_dec_err(d, "unterminated object");
        Val v = rt_json_dec_value(d);
        rt_tbl_set(t, key, v);
        rt_json_skip_ws(d);
        if (d->pos >= d->len) rt_json_dec_err(d, "unterminated object");
        if (d->s[d->pos] == ',') { d->pos++; continue; }
        if (d->s[d->pos] == '}') { d->pos++; break; }
        rt_json_dec_err(d, "expected ',' or '}'");
    }
    d->depth--;
    return rt_box_table(t);
}

static Val rt_json_dec_value(RtJsonDec* d) {
    rt_json_skip_ws(d);
    if (d->pos >= d->len) rt_json_dec_err(d, "unexpected end of input");
    unsigned char c = d->s[d->pos];
    if (c == '{') return rt_json_dec_object(d);
    if (c == '[') return rt_json_dec_array(d);
    if (c == '"') return rt_json_dec_string(d);
    if (c == '-' || isdigit(c)) return rt_json_dec_number(d);
    if (d->pos + 4 <= d->len && memcmp(d->s + d->pos, "true", 4) == 0) { d->pos += 4; return rt_box_bool(true); }
    if (d->pos + 5 <= d->len && memcmp(d->s + d->pos, "false", 5) == 0) { d->pos += 5; return rt_box_bool(false); }
    if (d->pos + 4 <= d->len && memcmp(d->s + d->pos, "null", 4) == 0) { d->pos += 4; return rt_nil(); }
    rt_json_dec_err(d, "unexpected character");
    return rt_nil();
}

static Val rt_json_decode(Str* s) {
    RtJsonDec d;
    d.s = s->data; d.len = s->len; d.pos = 0; d.depth = 0;
    Val v = rt_json_dec_value(&d);
    rt_json_skip_ws(&d);
    if (d.pos != d.len) rt_json_dec_err(&d, "unexpected trailing characters");
    return v;
}
`
