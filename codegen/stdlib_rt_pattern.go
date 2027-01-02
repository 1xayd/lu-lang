package codegen

// stdlibRTPattern implements Lua-style pattern matching (classes, sets,
// captures, anchors, quantifiers, balanced and frontier matches, back
// references) for string.match / gmatch / matches / gsub.
const stdlibRTPattern = `
/* ---------------- Lua-style pattern matching ---------------- */
typedef struct RtPatCap { const unsigned char* init; ptrdiff_t len; } RtPatCap;
typedef struct RtPatMatch {
    const unsigned char* src_init;
    const unsigned char* src_end;
    const unsigned char* p_end;
    int level;
    int depth;
    RtPatCap capture[32];
} RtPatMatch;
#define RT_PAT_MAXCAPS 32
#define RT_PAT_MAXDEPTH 200
#define RT_PAT_UNFINISHED (-1)
#define RT_PAT_POSITION (-2)

typedef struct RtPatResult {
    int found;
    const unsigned char* start;
    const unsigned char* end;
    int level;
    RtPatCap cap[RT_PAT_MAXCAPS];
} RtPatResult;

static int rt_pat_class(int c, int cl) {
    int res;
    switch (tolower(cl)) {
    case 'a': res = isalpha((unsigned char)c); break;
    case 'c': res = iscntrl((unsigned char)c); break;
    case 'd': res = isdigit((unsigned char)c); break;
    case 'g': res = isgraph((unsigned char)c); break;
    case 'l': res = islower((unsigned char)c); break;
    case 'p': res = ispunct((unsigned char)c); break;
    case 's': res = isspace((unsigned char)c); break;
    case 'u': res = isupper((unsigned char)c); break;
    case 'w': res = isalnum((unsigned char)c); break;
    case 'x': res = isxdigit((unsigned char)c); break;
    case 'z': res = (c == 0); break;
    default: return (cl == c);
    }
    /* Uppercase class letters (%D, %S, ...) are the complement of the
     * corresponding lowercase class. */
    if (isupper(cl)) res = !res;
    return res;
}

static int rt_pat_bracket_class(int c, const unsigned char* p, const unsigned char* ec) {
    int sig = 1;
    if (*(p + 1) == '^') { sig = 0; p++; }
    while (++p < ec) {
        if (*p == '%') {
            p++;
            if (rt_pat_class(c, *p)) return sig;
        } else if (*(p + 1) == '-' && (p + 2 < ec)) {
            p += 2;
            if (*(p - 2) <= c && c <= *p) return sig;
        } else if (*p == c) {
            return sig;
        }
    }
    return !sig;
}

static const unsigned char* rt_pat_class_end(RtPatMatch* ms, const unsigned char* p) {
    switch (*p++) {
    case '%':
        if (p >= ms->p_end) rt_die_msg("malformed pattern (ends with '%')");
        return p + 1;
    case '[': {
        if (p < ms->p_end && *p == '^') p++;
        for (;;) {
            if (p >= ms->p_end) rt_die_msg("malformed pattern (missing ']')");
            unsigned char c = *p++;
            if (c == '%' && p < ms->p_end) p++;
            if (p < ms->p_end && *p == ']') return p + 1;
            if (p >= ms->p_end) rt_die_msg("malformed pattern (missing ']')");
        }
    }
    default:
        return p;
    }
}

static int rt_pat_single(RtPatMatch* ms, const unsigned char* s, const unsigned char* p, const unsigned char* ep) {
    if (s >= ms->src_end) return 0;
    int c = *s;
    switch (*p) {
    case '.': return 1;
    case '%': return rt_pat_class(c, p[1]);
    case '[': return rt_pat_bracket_class(c, p, ep - 1);
    default: return (*p == c);
    }
}

static const unsigned char* rt_pat_match(RtPatMatch* ms, const unsigned char* s, const unsigned char* p);

static const unsigned char* rt_pat_match_balance(RtPatMatch* ms, const unsigned char* s, const unsigned char* p) {
    if (p + 1 >= ms->p_end) rt_die_msg("malformed pattern (missing arguments to '%b')");
    if (s >= ms->src_end || *s != *p) return NULL;
    int b = *p, e = *(p + 1);
    int cont = 1;
    const unsigned char* q = s + 1;
    while (q < ms->src_end) {
        if (*q == e) { if (--cont == 0) return q + 1; }
        else if (*q == b) cont++;
        q++;
    }
    return NULL;
}

static const unsigned char* rt_pat_max_expand(RtPatMatch* ms, const unsigned char* s, const unsigned char* p, const unsigned char* ep) {
    ptrdiff_t i = 0;
    while (rt_pat_single(ms, s + i, p, ep)) i++;
    while (i >= 0) {
        const unsigned char* res = rt_pat_match(ms, s + i, ep + 1);
        if (res) return res;
        i--;
    }
    return NULL;
}

static const unsigned char* rt_pat_min_expand(RtPatMatch* ms, const unsigned char* s, const unsigned char* p, const unsigned char* ep) {
    for (;;) {
        const unsigned char* res = rt_pat_match(ms, s, ep + 1);
        if (res) return res;
        if (rt_pat_single(ms, s, p, ep)) s++;
        else return NULL;
    }
}

static int rt_pat_capture_to_close(RtPatMatch* ms) {
    for (int level = ms->level - 1; level >= 0; level--) {
        if (ms->capture[level].len == RT_PAT_UNFINISHED) return level;
    }
    rt_die_msg("invalid pattern capture");
    return 0;
}

static const unsigned char* rt_pat_start_capture(RtPatMatch* ms, const unsigned char* s, const unsigned char* p, int what) {
    int level = ms->level;
    if (level >= RT_PAT_MAXCAPS) rt_die_msg("too many captures");
    ms->capture[level].len = what;
    ms->capture[level].init = s;
    ms->level = level + 1;
    const unsigned char* res = rt_pat_match(ms, s, p);
    if (res == NULL) ms->level--;
    return res;
}

static const unsigned char* rt_pat_end_capture(RtPatMatch* ms, const unsigned char* s, const unsigned char* p) {
    int l = rt_pat_capture_to_close(ms);
    const unsigned char* res;
    ms->capture[l].len = s - ms->capture[l].init;
    res = rt_pat_match(ms, s, p);
    if (res == NULL) ms->capture[l].len = RT_PAT_UNFINISHED;
    return res;
}

static const unsigned char* rt_pat_match_capture(RtPatMatch* ms, const unsigned char* s, int l) {
    l -= '1';
    if (l < 0 || l >= ms->level || ms->capture[l].len == RT_PAT_UNFINISHED) rt_die_msg("invalid capture index");
    ptrdiff_t len = ms->capture[l].len;
    if (len >= 0 && (ptrdiff_t)(ms->src_end - s) >= len && memcmp(ms->capture[l].init, s, (size_t)len) == 0) return s + len;
    return NULL;
}

static const unsigned char* rt_pat_match(RtPatMatch* ms, const unsigned char* s, const unsigned char* p) {
    if (ms->depth-- == 0) rt_die_msg("pattern too complex");
init:
    if (p != ms->p_end) {
        switch (*p) {
        case '(':
            if (p + 1 < ms->p_end && *(p + 1) == ')') s = rt_pat_start_capture(ms, s, p + 2, RT_PAT_POSITION);
            else s = rt_pat_start_capture(ms, s, p + 1, RT_PAT_UNFINISHED);
            break;
        case ')':
            s = rt_pat_end_capture(ms, s, p + 1);
            break;
        case '$':
            if (p + 1 != ms->p_end) goto dflt;
            s = (s == ms->src_end) ? s : NULL;
            break;
        case '%': {
            if (p + 1 >= ms->p_end) rt_die_msg("malformed pattern (ends with '%')");
            switch (*(p + 1)) {
            case 'b':
                s = rt_pat_match_balance(ms, s, p + 2);
                if (s != NULL) { p += 4; goto init; }
                break;
            case 'f': {
                p += 2;
                if (p >= ms->p_end || *p != '[') rt_die_msg("missing '[' after '%f' in pattern");
                const unsigned char* ep = rt_pat_class_end(ms, p);
                int prev = (s == ms->src_init) ? 0 : *(s - 1);
                int cur = (s < ms->src_end) ? *s : 0;
                if (!rt_pat_bracket_class(prev, p, ep - 1) && rt_pat_bracket_class(cur, p, ep - 1)) {
                    p = ep;
                    goto init;
                }
                s = NULL;
                break;
            }
            case '0': case '1': case '2': case '3': case '4':
            case '5': case '6': case '7': case '8': case '9':
                s = rt_pat_match_capture(ms, s, *(p + 1));
                if (s != NULL) { p += 2; goto init; }
                break;
            default:
                goto dflt;
            }
            break;
        }
        default: dflt: {
            const unsigned char* ep = rt_pat_class_end(ms, p);
            if (!rt_pat_single(ms, s, p, ep)) {
                if (*ep == '*' || *ep == '?' || *ep == '-') { p = ep + 1; goto init; }
                s = NULL;
            } else {
                switch (*ep) {
                case '?': {
                    const unsigned char* res = rt_pat_match(ms, s + 1, ep + 1);
                    if (res != NULL) s = res;
                    else { p = ep + 1; goto init; }
                    break;
                }
                case '+':
                    s++;
                    /* fallthrough */
                case '*':
                    s = rt_pat_max_expand(ms, s, p, ep);
                    break;
                case '-':
                    s = rt_pat_min_expand(ms, s, p, ep);
                    break;
                default:
                    s++;
                    p = ep;
                    goto init;
                }
            }
            break;
        }
        }
    }
    ms->depth++;
    return s;
}

/* init1 is the 1-based byte starting position; anchored forces a match only
 * at init1. p..p_end is the pattern (already stripped of any leading '^'). */
static void rt_pat_search_raw(Str* s, const unsigned char* p, const unsigned char* p_end, int64_t init1, int anchored, RtPatResult* out) {
    memset(out, 0, sizeof(*out));
    const unsigned char* src = s->data;
    const unsigned char* src_end = src + s->len;
    if (init1 < 1) init1 = 1;
    if (init1 > s->len + 1) return;
    const unsigned char* s1 = src + (init1 - 1);
    for (;;) {
        RtPatMatch ms;
        ms.src_init = src; ms.src_end = src_end; ms.p_end = p_end; ms.level = 0; ms.depth = RT_PAT_MAXDEPTH;
        const unsigned char* res = rt_pat_match(&ms, s1, p);
        if (res != NULL) {
            out->found = 1; out->start = s1; out->end = res; out->level = ms.level;
            for (int i = 0; i < ms.level && i < RT_PAT_MAXCAPS; i++) out->cap[i] = ms.capture[i];
            return;
        }
        if (anchored || s1 >= src_end) break;
        s1++;
    }
}

static void rt_pat_search(Str* s, Str* pat, int64_t init1, int allow_anchor, RtPatResult* out) {
    const unsigned char* p = pat->data;
    const unsigned char* p_end = pat->data + pat->len;
    int anchored = 0;
    if (allow_anchor && p < p_end && *p == '^') { anchored = 1; p++; }
    if (init1 < 0) init1 = s->len + init1 + 1;
    if (init1 < 1) init1 = 1;
    rt_pat_search_raw(s, p, p_end, init1, anchored, out);
}

static Val rt_pat_cap_value(Str* s, const RtPatResult* r, int idx) {
    if (r->cap[idx].len == RT_PAT_POSITION) {
        return rt_box_int((int64_t)(r->cap[idx].init - s->data) + 1);
    }
    int64_t n = (int64_t)r->cap[idx].len;
    if (n < 0) rt_die_msg("unfinished capture");
    Str* out = rt_str_new(n);
    if (n) memcpy(out->data, r->cap[idx].init, (size_t)n);
    return rt_box_str(out);
}

/* Returns the first capture (string or 1-based position) when the pattern has
 * captures, otherwise the whole match; nil when there is no match. */
static Val rt_pat_match_val(Str* s, Str* pat, int64_t init1) {
    RtPatResult r;
    rt_pat_search(s, pat, init1, 1, &r);
    if (!r.found) return rt_nil();
    if (r.level > 0) return rt_pat_cap_value(s, &r, 0);
    Str* out = rt_str_new((int64_t)(r.end - r.start));
    if (r.end > r.start) memcpy(out->data, r.start, (size_t)(r.end - r.start));
    return rt_box_str(out);
}

static Ret rt_pat_match_ret(Str* s, Str* pat, int64_t init1) {
    Ret out = rt_ret_empty();
    RtPatResult r;
    rt_pat_search(s, pat, init1, 1, &r);
    if (!r.found) { rt_ret_push(&out, rt_nil()); return out; }
    if (r.level > 0) {
        for (int i = 0; i < r.level; i++) rt_ret_push(&out, rt_pat_cap_value(s, &r, i));
        return out;
    }
    Str* m = rt_str_new((int64_t)(r.end - r.start));
    if (r.end > r.start) memcpy(m->data, r.start, (size_t)(r.end - r.start));
    rt_ret_push(&out, rt_box_str(m));
    return out;
}

static Val rt_pat_matches(Str* s, Str* pat, int64_t init1) {
    Tbl* t = rt_tbl_new();
    int64_t idx = 1;
    if (init1 < 0) init1 = s->len + init1 + 1;
    if (init1 < 1) init1 = 1;
    int64_t pos = init1 - 1; /* 0-based next search offset */
    if (pos > s->len) return rt_box_table(t);
    for (;;) {
        RtPatResult r;
        rt_pat_search(s, pat, pos + 1, 1, &r);
        if (!r.found) break;
        Val v;
        if (r.level > 0) v = rt_pat_cap_value(s, &r, 0);
        else {
            Str* out = rt_str_new((int64_t)(r.end - r.start));
            if (r.end > r.start) memcpy(out->data, r.start, (size_t)(r.end - r.start));
            v = rt_box_str(out);
        }
        rt_tbl_set_i(t, idx++, v);
        int64_t mstart = (int64_t)(r.start - s->data);
        int64_t mend = (int64_t)(r.end - s->data);
        pos = (mend == mstart) ? mend + 1 : mend;
        if (pos > s->len) break;
    }
    return rt_box_table(t);
}

typedef struct RtGmatchEnv {
    Str* s;
    Str* pat;
    int64_t pos; /* 0-based next start offset */
    int done;
} RtGmatchEnv;

static Val rt_pat_gmatch_next(void* envp, int argc, Val* argv) {
    (void)argc; (void)argv;
    RtGmatchEnv* e = (RtGmatchEnv*)envp;
    if (e->done) return rt_nil();
    for (;;) {
        if (e->pos > e->s->len) { e->done = 1; return rt_nil(); }
        RtPatResult r;
        rt_pat_search_raw(e->s, e->pat->data, e->pat->data + e->pat->len, e->pos + 1, 0, &r);
        if (!r.found) { e->done = 1; return rt_nil(); }
        int64_t mstart = (int64_t)(r.start - e->s->data);
        int64_t mend = (int64_t)(r.end - e->s->data);
        e->pos = (mend == mstart) ? mend + 1 : mend;
        if (r.level > 0) return rt_pat_cap_value(e->s, &r, 0);
        Str* out = rt_str_new(mend - mstart);
        if (mend > mstart) memcpy(out->data, r.start, (size_t)(mend - mstart));
        return rt_box_str(out);
    }
}

static Val rt_pat_gmatch(Str* s, Str* pat, int64_t init1) {
    RtGmatchEnv* env = (RtGmatchEnv*)gc_alloc(sizeof(RtGmatchEnv));
    env->s = s; env->pat = pat; env->done = 0;
    if (init1 < 0) init1 = s->len + init1 + 1;
    if (init1 < 1) init1 = 1;
    env->pos = init1 - 1;
    if (env->pos > s->len) env->done = 1;
    return rt_box_func(rt_clo_new(rt_pat_gmatch_next, env));
}

/* Appends one capture (or the whole match for idx < 0) to a replacement. */
static void rt_pat_add_capture(Str* s, RtPatMatch* ms, const unsigned char* subj, const unsigned char* e, int idx,
                               char** out, size_t* len, size_t* cap) {
    if (idx < 0) {
        if (e > subj) rt_sb_append(out, len, cap, (const char*)subj, (size_t)(e - subj));
        return;
    }
    if (idx >= ms->level) {
        if (idx == 0) { rt_sb_append(out, len, cap, (const char*)subj, (size_t)(e - subj)); return; }
        rt_die_msg("invalid capture index in replacement");
    }
    if (ms->capture[idx].len == RT_PAT_POSITION) {
        char nb[32];
        int n = snprintf(nb, sizeof nb, "%lld", (long long)((int64_t)(ms->capture[idx].init - s->data) + 1));
        rt_sb_append(out, len, cap, nb, (size_t)n);
        return;
    }
    if (ms->capture[idx].len == RT_PAT_UNFINISHED) rt_die_msg("unfinished capture");
    if (ms->capture[idx].len > 0) rt_sb_append(out, len, cap, (const char*)ms->capture[idx].init, (size_t)ms->capture[idx].len);
}

static void rt_pat_invalid_repl(Val v) {
    const char* what = "value";
    switch (v.tag) {
    case T_BOOL: what = "boolean"; break;
    case T_TABLE: what = "table"; break;
    case T_FUNC: what = "function"; break;
    case T_NIL: what = "nil"; break;
    default: what = "value"; break;
    }
    char msg[64];
    snprintf(msg, sizeof msg, "invalid replacement value (a %s)", what);
    rt_die_msg(msg);
}

static void rt_pat_add_value(Str* s, RtPatMatch* ms, const unsigned char* subj, const unsigned char* e, Val repl,
                             char** out, size_t* len, size_t* cap) {
    if (repl.tag == T_STR || repl.tag == T_INT || repl.tag == T_FLOAT) {
        Str* rep = (repl.tag == T_STR) ? repl.u.s : rt_val_fmt(repl);
        for (int64_t k = 0; k < rep->len; k++) {
            unsigned char c = rep->data[k];
            if (c != '%') { rt_sb_append(out, len, cap, (const char*)&c, 1); continue; }
            k++;
            if (k >= rep->len) rt_die_msg("invalid use of '%' in replacement string");
            unsigned char d = rep->data[k];
            if (d == '%') { rt_sb_append(out, len, cap, "%", 1); }
            else if (d >= '0' && d <= '9') rt_pat_add_capture(s, ms, subj, e, d == '0' ? -1 : (d - '1'), out, len, cap);
            else rt_die_msg("invalid use of '%' in replacement string");
        }
        return;
    }
    Val key;
    if (ms->level > 0) {
        if (ms->capture[0].len == RT_PAT_POSITION) key = rt_box_int((int64_t)(ms->capture[0].init - s->data) + 1);
        else {
            int64_t n = (int64_t)ms->capture[0].len;
            Str* ks = rt_str_new(n < 0 ? 0 : n);
            if (n > 0) memcpy(ks->data, ms->capture[0].init, (size_t)n);
            key = rt_box_str(ks);
        }
    } else {
        Str* ks = rt_str_new((int64_t)(e - subj));
        if (e > subj) memcpy(ks->data, subj, (size_t)(e - subj));
        key = rt_box_str(ks);
    }
    Val res = rt_nil();
    if (repl.tag == T_TABLE) {
        if (ms->level > 0) {
            int64_t n = (int64_t)ms->capture[0].len;
            if (ms->capture[0].len == RT_PAT_POSITION) key = rt_box_int((int64_t)(ms->capture[0].init - s->data) + 1);
            else if (n < 0) rt_die_msg("unfinished capture");
        }
        res = rt_tbl_get(repl.u.t, key);
        if (res.tag == T_NIL || (res.tag == T_BOOL && !res.u.b)) {
            rt_pat_add_capture(s, ms, subj, e, -1, out, len, cap);
            return;
        }
        if (res.tag != T_STR && res.tag != T_INT && res.tag != T_FLOAT) rt_pat_invalid_repl(res);
    } else if (repl.tag == T_FUNC) {
        Val args[RT_PAT_MAXCAPS];
        int argc = 0;
        if (ms->level == 0) { args[argc++] = key; }
        else {
            for (int i = 0; i < ms->level && i < RT_PAT_MAXCAPS; i++) {
                if (ms->capture[i].len == RT_PAT_POSITION) args[argc++] = rt_box_int((int64_t)(ms->capture[i].init - s->data) + 1);
                else {
                    int64_t n = (int64_t)ms->capture[i].len;
                    if (n < 0) rt_die_msg("unfinished capture");
                    Str* cs = rt_str_new(n);
                    if (n > 0) memcpy(cs->data, ms->capture[i].init, (size_t)n);
                    args[argc++] = rt_box_str(cs);
                }
            }
        }
        res = rt_call(repl, argc, args);
        if (res.tag == T_NIL || (res.tag == T_BOOL && !res.u.b)) {
            rt_pat_add_capture(s, ms, subj, e, -1, out, len, cap);
            return;
        }
        if (res.tag != T_STR && res.tag != T_INT && res.tag != T_FLOAT) rt_pat_invalid_repl(res);
    } else {
        rt_die_msg("string.gsub: replacement must be a string, function or table");
    }
    Str* rs = rt_val_fmt(res);
    rt_sb_append(out, len, cap, (const char*)rs->data, (size_t)rs->len);
}

static Ret rt_pat_gsub_ret(Str* src, Str* pat, Val repl, int64_t maxn, int hasMax) {
    if (!(repl.tag == T_STR || repl.tag == T_INT || repl.tag == T_FLOAT || repl.tag == T_TABLE || repl.tag == T_FUNC))
        rt_die_msg("string.gsub: replacement must be a string, function or table");
    char* out = NULL; size_t len = 0, cap = 0;
    const unsigned char* p = pat->data;
    const unsigned char* p_end = pat->data + pat->len;
    int anchor = 0;
    if (p < p_end && *p == '^') { anchor = 1; p++; }
    if (!hasMax) maxn = INT64_MAX;
    if (maxn < 0) maxn = 0;
    const unsigned char* src_init = src->data;
    const unsigned char* src_end = src->data + src->len;
    const unsigned char* cur = src_init;
    const unsigned char* lastmatch = NULL;
    int64_t n = 0;
    while (n < maxn) {
        RtPatMatch ms;
        ms.src_init = src_init; ms.src_end = src_end; ms.p_end = p_end; ms.level = 0; ms.depth = RT_PAT_MAXDEPTH;
        const unsigned char* e = rt_pat_match(&ms, cur, p);
        if (e != NULL && e != lastmatch) {
            n++;
            rt_pat_add_value(src, &ms, cur, e, repl, &out, &len, &cap);
            cur = lastmatch = e;
        } else if (cur < src_end) {
            rt_sb_append(&out, &len, &cap, (const char*)cur, 1);
            cur++;
        } else {
            break;
        }
        if (anchor) break;
    }
    if (cur < src_end) rt_sb_append(&out, &len, &cap, (const char*)cur, (size_t)(src_end - cur));
    Str* res = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    Ret r = rt_ret_empty();
    rt_ret_push(&r, rt_box_str(res));
    rt_ret_push(&r, rt_box_int(n));
    return r;
}
`
