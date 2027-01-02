package codegen

// stdlibRTMisc implements random, date, log and filesystem helpers.
const stdlibRTMisc = `
/* ---------------- random (xorshift64*, thread-local state) ---------------- */
static RT_THREAD_LOCAL uint64_t rt_rand_state = 0x853c49e6748fea9bULL;
static uint64_t rt_rand_next_raw(void) {
    uint64_t x = rt_rand_state;
    x ^= x >> 12; x ^= x << 25; x ^= x >> 27;
    rt_rand_state = x;
    return x * 2685821657736338717ULL;
}
static void rt_rand_seed(uint64_t seed) {
    uint64_t z = seed + 0x9e3779b97f4a7c15ULL;
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
    z = z ^ (z >> 31);
    rt_rand_state = z ? z : 0x9e3779b97f4a7c15ULL;
}
static uint64_t rt_rand_bounded(uint64_t bound) {
    uint64_t threshold = (0u - bound) % bound;
    for (;;) {
        uint64_t r = rt_rand_next_raw();
        if (r >= threshold) return r % bound;
    }
}
static Val rt_rand_int(int64_t lo, int64_t hi) {
    if (lo > hi) rt_die_msg("random.int: empty range (lo > hi)");
    uint64_t span = (uint64_t)hi - (uint64_t)lo;
    if (span == UINT64_MAX) rt_die_msg("random.int: range too large");
    return rt_box_int((int64_t)((uint64_t)lo + rt_rand_bounded(span + 1)));
}
static Val rt_rand_float(double lo, double hi) {
    double u = (double)(rt_rand_next_raw() >> 11) * (1.0 / 9007199254740992.0);
    return rt_box_float(lo + (hi - lo) * u);
}
static Val rt_rand_float_opt(Val a, Val b) {
    double lo = 0.0, hi = 1.0;
    if (a.tag != T_NIL) { lo = 0.0; hi = rt_unbox_f(a); }
    if (b.tag != T_NIL) { lo = rt_unbox_f(a); hi = rt_unbox_f(b); }
    return rt_rand_float(lo, hi);
}
static Val rt_rand_choice(Val tv) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("random.choice expects a table");
    Tbl* t = tv.u.t;
    if (t->arrlen > 0) return rt_tbl_arr_get(t, (int64_t)rt_rand_bounded((uint64_t)t->arrlen));
    int64_t count = 0;
    for (int64_t i = 0; i < t->hcap; i++) {
        Val k = t->hash[i].key;
        if (k.tag == T_NIL || k.tag == T_DEAD) continue;
        if (t->hash[i].val.tag == T_NIL) continue;
        count++;
    }
    if (count == 0) rt_die_msg("random.choice: empty table");
    int64_t pick = (int64_t)rt_rand_bounded((uint64_t)count), cur = 0;
    for (int64_t i = 0; i < t->hcap; i++) {
        Val k = t->hash[i].key;
        if (k.tag == T_NIL || k.tag == T_DEAD) continue;
        if (t->hash[i].val.tag == T_NIL) continue;
        if (cur++ == pick) return t->hash[i].val;
    }
    return rt_nil();
}
static Val rt_rand_shuffle(Val tv) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("random.shuffle expects a table");
    Tbl* t = tv.u.t;
    for (int64_t i = t->arrlen - 1; i > 0; i--) {
        int64_t j = (int64_t)rt_rand_bounded((uint64_t)(i + 1));
        Val a = rt_tbl_arr_get(t, i), b = rt_tbl_arr_get(t, j);
        rt_tbl_arr_set(t, i, b);
        rt_tbl_arr_set(t, j, a);
    }
    return tv;
}
static Val rt_rand_bytes(int64_t n) {
    if (n < 0) rt_die_msg("random.bytes: negative length");
    Str* s = rt_str_new(n);
    for (int64_t i = 0; i < n; i++) s->data[i] = (unsigned char)(rt_rand_next_raw() & 0xFF);
    return rt_box_str(s);
}

/* ---------------- date / time ---------------- */
static int rt_date_local(time_t t, struct tm* out) {
#ifdef _WIN32
    return localtime_s(out, &t) == 0;
#else
    return localtime_r(&t, out) != NULL;
#endif
}
static int rt_date_gmt(time_t t, struct tm* out) {
#ifdef _WIN32
    return gmtime_s(out, &t) == 0;
#else
    return gmtime_r(&t, out) != NULL;
#endif
}
static int64_t rt_date_now_s(void) { return (int64_t)time(NULL); }
static int64_t rt_date_now_ms(void) {
#ifdef _WIN32
    FILETIME ft;
    GetSystemTimeAsFileTime(&ft);
    ULARGE_INTEGER ui;
    ui.LowPart = ft.dwLowDateTime;
    ui.HighPart = ft.dwHighDateTime;
    return (int64_t)((ui.QuadPart - 116444736000000000ULL) / 10000ULL);
#else
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (int64_t)ts.tv_sec * 1000 + (int64_t)(ts.tv_nsec / 1000000L);
#endif
}
static int64_t rt_date_days_from_civil(int y, int m, int d) {
    y -= m <= 2;
    int64_t era = (y >= 0 ? y : y - 399) / 400;
    unsigned yoe = (unsigned)(y - era * 400);
    unsigned doy = (unsigned)((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5 + d - 1);
    unsigned doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    return era * 146097 + (int64_t)doe - 719468;
}
static int64_t rt_date_epoch_utc(int y, int mo, int d, int h, int mi, int s) {
    return rt_date_days_from_civil(y, mo, d) * 86400 + (int64_t)h * 3600 + (int64_t)mi * 60 + s;
}
static Str* rt_date_format_impl(Str* fmt, int64_t epoch, int utc) {
    time_t t = (time_t)epoch;
    struct tm tm;
    if (utc) { if (!rt_date_gmt(t, &tm)) rt_die_msg("date: time out of range"); }
    else { if (!rt_date_local(t, &tm)) rt_die_msg("date: time out of range"); }
    char buf[4096];
    size_t n = strftime(buf, sizeof buf, (const char*)fmt->data, &tm);
    return rt_str_lit(buf, (int64_t)n);
}
static Str* rt_os_date(Str* fmt, int64_t epoch) {
    if (fmt->len > 0 && fmt->data[0] == '!') {
        return rt_date_format_impl(rt_str_lit((const char*)fmt->data + 1, fmt->len - 1), epoch, 1);
    }
    return rt_date_format_impl(fmt, epoch, 0);
}
static Val rt_os_difftime(Val a, Val b) { return rt_box_float(rt_num_d(a) - rt_num_d(b)); }
static Val rt_date_parts(int64_t epoch, int utc) {
    time_t t = (time_t)epoch;
    struct tm tm;
    if (utc) { if (!rt_date_gmt(t, &tm)) rt_die_msg("date.parts: time out of range"); }
    else { if (!rt_date_local(t, &tm)) rt_die_msg("date.parts: time out of range"); }
    Tbl* r = rt_tbl_new();
    rt_tbl_set(r, rt_box_str(rt_str_lit("year", 4)), rt_box_int(tm.tm_year + 1900));
    rt_tbl_set(r, rt_box_str(rt_str_lit("month", 5)), rt_box_int(tm.tm_mon + 1));
    rt_tbl_set(r, rt_box_str(rt_str_lit("day", 3)), rt_box_int(tm.tm_mday));
    rt_tbl_set(r, rt_box_str(rt_str_lit("hour", 4)), rt_box_int(tm.tm_hour));
    rt_tbl_set(r, rt_box_str(rt_str_lit("min", 3)), rt_box_int(tm.tm_min));
    rt_tbl_set(r, rt_box_str(rt_str_lit("sec", 3)), rt_box_int(tm.tm_sec));
    rt_tbl_set(r, rt_box_str(rt_str_lit("wday", 4)), rt_box_int(tm.tm_wday + 1));
    rt_tbl_set(r, rt_box_str(rt_str_lit("yday", 4)), rt_box_int(tm.tm_yday + 1));
    rt_tbl_set(r, rt_box_str(rt_str_lit("isdst", 5)), rt_box_bool(tm.tm_isdst > 0));
    rt_tbl_set(r, rt_box_str(rt_str_lit("epoch", 5)), rt_box_int(epoch));
    return rt_box_table(r);
}
static int rt_date_is_leap(int y) {
    return (y % 4 == 0 && y % 100 != 0) || y % 400 == 0;
}
static int rt_date_days_in_month(int y, int mo) {
    static const int md[12] = { 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31 };
    if (mo < 1 || mo > 12) return 0;
    if (mo == 2 && rt_date_is_leap(y)) return 29;
    return md[mo - 1];
}
static int64_t rt_date_field(Tbl* t, const char* key, int64_t def, int required) {
    Val v = rt_tbl_get(t, rt_box_str(rt_str_lit(key, (int64_t)strlen(key))));
    if (v.tag == T_NIL) {
        if (required) {
            char b[96];
            snprintf(b, sizeof b, "date.from_parts: missing field '%s'", key);
            rt_die_msg(b);
        }
        return def;
    }
    if (v.tag == T_INT) return v.u.i;
    if (v.tag == T_FLOAT) return rt_double_to_int_checked(v.u.f, "date.from_parts: expected integer field");
    char b[96];
    snprintf(b, sizeof b, "date.from_parts: field '%s' must be a number", key);
    rt_die_msg(b);
    return 0;
}
static int64_t rt_date_from_parts(Val tv, int utc) {
    if (tv.tag != T_TABLE || !tv.u.t) rt_die_msg("date.from_parts expects a table");
    Tbl* t = tv.u.t;
    int64_t y64 = rt_date_field(t, "year", 0, 1);
    int64_t mo64 = rt_date_field(t, "month", 0, 1);
    int64_t d64 = rt_date_field(t, "day", 0, 1);
    int64_t h64 = rt_date_field(t, "hour", 0, 0);
    int64_t mi64 = rt_date_field(t, "min", 0, 0);
    int64_t s64 = rt_date_field(t, "sec", 0, 0);
    if (y64 < -9999 || y64 > 9999) rt_die_msg("date.from_parts: year out of range");
    if (mo64 < 1 || mo64 > 12 || d64 < 1 || d64 > rt_date_days_in_month((int)y64, (int)mo64))
        rt_die_msg("date.from_parts: invalid month or day");
    if (h64 < 0 || h64 > 23 || mi64 < 0 || mi64 > 59 || s64 < 0 || s64 > 60)
        rt_die_msg("date.from_parts: invalid time field");
    int y = (int)y64, mo = (int)mo64, d = (int)d64, h = (int)h64, mi = (int)mi64, s = (int)s64;
    if (utc) return rt_date_epoch_utc(y, mo, d, h, mi, s);
    struct tm tm;
    memset(&tm, 0, sizeof tm);
    tm.tm_year = y - 1900; tm.tm_mon = mo - 1; tm.tm_mday = d;
    tm.tm_hour = h; tm.tm_min = mi; tm.tm_sec = s;
    tm.tm_isdst = -1;
    Val isdst = rt_tbl_get(t, rt_box_str(rt_str_lit("isdst", 5)));
    if (isdst.tag == T_BOOL) tm.tm_isdst = isdst.u.b ? 1 : 0;
    time_t r = mktime(&tm);
    if (r == (time_t)-1) rt_die_msg("date.from_parts: time cannot be represented");
    return (int64_t)r;
}
static Str* rt_date_iso8601(int64_t epoch) {
    struct tm tm;
    if (!rt_date_gmt((time_t)epoch, &tm)) rt_die_msg("date.iso8601: time out of range");
    char buf[32];
    int n = snprintf(buf, sizeof buf, "%04d-%02d-%02dT%02d:%02d:%02dZ", tm.tm_year + 1900, tm.tm_mon + 1, tm.tm_mday, tm.tm_hour, tm.tm_min, tm.tm_sec);
    if (n < 0) n = 0;
    return rt_str_lit(buf, n);
}
static int rt_date_digits(const unsigned char* p, int n, int* out) {
    int v = 0;
    for (int i = 0; i < n; i++) {
        if (p[i] < '0' || p[i] > '9') return 0;
        v = v * 10 + (p[i] - '0');
    }
    *out = v;
    return 1;
}
static int64_t rt_date_parse(Str* s) {
    const unsigned char* p = s->data;
    int n = (int)s->len, i = 0;
    int y, mo, d, h = 0, mi = 0, se = 0, off = 0;
    if (n < 10 || !rt_date_digits(p, 4, &y) || p[4] != '-' || !rt_date_digits(p + 5, 2, &mo) || p[7] != '-' || !rt_date_digits(p + 8, 2, &d))
        rt_die_msg("date.parse: invalid ISO 8601 date (expected YYYY-MM-DD)");
    i = 10;
    if (i < n && (p[i] == 'T' || p[i] == 't' || p[i] == ' ')) {
        i++;
        if (i + 5 > n || !rt_date_digits(p + i, 2, &h) || p[i + 2] != ':' || !rt_date_digits(p + i + 3, 2, &mi))
            rt_die_msg("date.parse: invalid time (expected HH:MM)");
        i += 5;
        if (i < n && p[i] == ':') {
            if (i + 3 > n || !rt_date_digits(p + i + 1, 2, &se)) rt_die_msg("date.parse: invalid seconds");
            i += 3;
        }
        if (i < n && p[i] == '.') {
            i++;
            int fd = 0;
            while (i < n && p[i] >= '0' && p[i] <= '9') { i++; fd++; }
            if (fd == 0) rt_die_msg("date.parse: invalid fractional seconds");
        }
        if (i < n && (p[i] == 'Z' || p[i] == 'z')) {
            i++;
        } else if (i < n && (p[i] == '+' || p[i] == '-')) {
            int sign = p[i] == '-' ? -1 : 1;
            int oh, om = 0;
            if (i + 3 > n || !rt_date_digits(p + i + 1, 2, &oh)) rt_die_msg("date.parse: invalid timezone offset");
            i += 3;
            if (i < n && p[i] == ':') {
                if (i + 3 > n || !rt_date_digits(p + i + 1, 2, &om)) rt_die_msg("date.parse: invalid timezone offset");
                i += 3;
            } else if (i + 2 <= n && p[i] >= '0' && p[i] <= '9') {
                if (!rt_date_digits(p + i, 2, &om)) rt_die_msg("date.parse: invalid timezone offset");
                i += 2;
            }
            if (oh > 23 || om > 59) rt_die_msg("date.parse: invalid timezone offset");
            off = sign * (oh * 3600 + om * 60);
        }
    }
    while (i < n && (p[i] == ' ' || p[i] == '\t')) i++;
    if (i != n) rt_die_msg("date.parse: trailing characters");
    if (mo < 1 || mo > 12 || d < 1 || d > rt_date_days_in_month(y, mo) || h > 23 || mi > 59 || se > 60) rt_die_msg("date.parse: field out of range");
    return rt_date_epoch_utc(y, mo, d, h, mi, se) - off;
}

/* ---------------- logging ---------------- */
static int rt_log_level = 1;      /* 0 debug, 1 info, 2 warn, 3 error, 4 off */
static int rt_log_timestamp = 0;  /* disabled by default for deterministic output */
static FILE* rt_log_file = NULL;  /* NULL = stderr */
static const char* rt_log_level_name(int level) {
    switch (level) {
    case 0: return "DEBUG";
    case 1: return "INFO";
    case 2: return "WARN";
    case 3: return "ERROR";
    default: return "OFF";
    }
}
static int rt_log_parse_level(Val v, const char* what) {
    if (v.tag == T_INT && v.u.i >= 0 && v.u.i <= 4) return (int)v.u.i;
    if (v.tag == T_STR && v.u.s) {
        Str* s = v.u.s;
        if (s->len == 5 && memcmp(s->data, "debug", 5) == 0) return 0;
        if (s->len == 4 && memcmp(s->data, "info", 4) == 0) return 1;
        if (s->len == 4 && memcmp(s->data, "warn", 4) == 0) return 2;
        if (s->len == 5 && memcmp(s->data, "error", 5) == 0) return 3;
        if (s->len == 3 && memcmp(s->data, "off", 3) == 0) return 4;
    }
    rt_die_msg(what);
    return 1;
}
static Str* rt_log_get_level(void) {
    switch (rt_log_level) {
    case 0: return rt_str_lit("debug", 5);
    case 1: return rt_str_lit("info", 4);
    case 2: return rt_str_lit("warn", 4);
    case 3: return rt_str_lit("error", 5);
    default: return rt_str_lit("off", 3);
    }
}
static void rt_log_set_level(Val v) {
    rt_log_level = rt_log_parse_level(v, "log.set_level: expected debug/info/warn/error/off or 0..4");
}
static void rt_log_emit(int level, int argc, Val* argv) {
    if (rt_log_level >= 4 || level < rt_log_level) return;
    FILE* f = rt_log_file ? rt_log_file : stderr;
    char* out = NULL; size_t len = 0, cap = 0;
    if (rt_log_timestamp) {
        int64_t ms = rt_date_now_ms();
        time_t t = (time_t)(ms / 1000);
        struct tm tm;
        if (rt_date_gmt(t, &tm)) {
            char tb[40];
            int n = snprintf(tb, sizeof tb, "%04d-%02d-%02dT%02d:%02d:%02dZ ", tm.tm_year + 1900, tm.tm_mon + 1, tm.tm_mday, tm.tm_hour, tm.tm_min, tm.tm_sec);
            if (n > 0) rt_sb_append(&out, &len, &cap, tb, (size_t)n);
        }
    }
    const char* lname = rt_log_level_name(level);
    rt_sb_append(&out, &len, &cap, "[", 1);
    rt_sb_append(&out, &len, &cap, lname, strlen(lname));
    rt_sb_append(&out, &len, &cap, "] ", 2);
    for (int i = 0; i < argc; i++) {
        if (i) rt_sb_append(&out, &len, &cap, " ", 1);
        Str* s = rt_val_fmt(argv[i]);
        rt_sb_append(&out, &len, &cap, (const char*)s->data, (size_t)s->len);
    }
    rt_sb_append(&out, &len, &cap, "\n", 1);
    if (len) fwrite(out, 1, len, f);
    fflush(f);
    free(out);
}
static void rt_log_set_sink(Val v) {
    if (v.tag == T_NIL || (v.tag == T_STR && v.u.s && v.u.s->len == 0)) {
        if (rt_log_file) { fclose(rt_log_file); rt_log_file = NULL; }
        return;
    }
    if (v.tag != T_STR || !v.u.s) rt_die_msg("log.set_sink expects a path string or nil");
    FILE* f = fopen((const char*)v.u.s->data, "ab");
    if (!f) rt_die_msg("log.set_sink: cannot open log file for append");
    if (rt_log_file) fclose(rt_log_file);
    rt_log_file = f;
}

/* ---------------- filesystem helpers ---------------- */
typedef struct RtFsStat { int is_dir; int is_link; int exists; int64_t size; int64_t mtime_ns; } RtFsStat;
typedef struct RtFsEnt { char* name; int is_dir; int is_link; } RtFsEnt;
typedef struct RtFsList { RtFsEnt* e; int n, cap; } RtFsList;

static void rt_fs_list_free(RtFsList* l) {
    for (int i = 0; i < l->n; i++) free(l->e[i].name);
    free(l->e);
    l->e = NULL; l->n = 0; l->cap = 0;
}
static void rt_fs_list_add(RtFsList* l, const char* name, int is_dir, int is_link) {
    if (l->n == l->cap) {
        l->cap = l->cap ? l->cap * 2 : 16;
        l->e = (RtFsEnt*)realloc(l->e, (size_t)l->cap * sizeof(RtFsEnt));
        if (!l->e) rt_die_msg("out of memory");
    }
    l->e[l->n].name = (char*)malloc(strlen(name) + 1);
    if (!l->e[l->n].name) rt_die_msg("out of memory");
    strcpy(l->e[l->n].name, name);
    l->e[l->n].is_dir = is_dir; l->e[l->n].is_link = is_link;
    l->n++;
}

#ifdef _WIN32
static RtFsStat rt_fs_stat_raw(const char* path, int follow) {
    RtFsStat st; memset(&st, 0, sizeof st);
    WIN32_FILE_ATTRIBUTE_DATA d;
    (void)follow;
    if (!GetFileAttributesExA(path, GetFileExInfoStandard, &d)) return st;
    st.exists = 1;
    st.is_dir = (d.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) ? 1 : 0;
    st.is_link = (d.dwFileAttributes & FILE_ATTRIBUTE_REPARSE_POINT) ? 1 : 0;
    st.size = ((int64_t)d.nFileSizeHigh << 32) | (int64_t)d.nFileSizeLow;
    ULARGE_INTEGER ui; ui.LowPart = d.ftLastWriteTime.dwLowDateTime; ui.HighPart = d.ftLastWriteTime.dwHighDateTime;
    st.mtime_ns = ((int64_t)ui.QuadPart - 116444736000000000LL) * 100LL;
    return st;
}
static int rt_fs_list_dir(const char* path, RtFsList* out) {
    memset(out, 0, sizeof *out);
    if (!path || !*path) return 0;
    if (strpbrk(path, "*?")) return 0;
    char pat[4096];
    size_t pl = strlen(path);
    int n = snprintf(pat, sizeof pat, "%s%s*", path, (pl > 0 && (path[pl - 1] == '/' || path[pl - 1] == '\\')) ? "" : "/");
    if (n <= 0 || n >= (int)sizeof pat) return 0;
    WIN32_FIND_DATAA fd;
    HANDLE h = FindFirstFileA(pat, &fd);
    if (h == INVALID_HANDLE_VALUE) return 0;
    do {
        if (strcmp(fd.cFileName, ".") == 0 || strcmp(fd.cFileName, "..") == 0) continue;
        rt_fs_list_add(out, fd.cFileName, (fd.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) ? 1 : 0, (fd.dwFileAttributes & FILE_ATTRIBUTE_REPARSE_POINT) ? 1 : 0);
    } while (FindNextFileA(h, &fd));
    FindClose(h);
    return 1;
}
static int rt_fs_mkdir_one(const char* path) { return _mkdir(path) == 0; }
static int rt_fs_rmdir_one(const char* path) { return _rmdir(path) == 0; }
static int rt_fs_unlink_one(const char* path) { return _unlink(path) == 0; }
static int rt_fs_rename_raw(const char* a, const char* b) {
    return MoveFileExA(a, b, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH) != 0;
}
#else
static RtFsStat rt_fs_stat_raw(const char* path, int follow) {
    RtFsStat st; memset(&st, 0, sizeof st);
    struct stat sb;
    int r = follow ? stat(path, &sb) : lstat(path, &sb);
    if (r != 0) return st;
    st.exists = 1;
    st.is_link = S_ISLNK(sb.st_mode) ? 1 : 0;
    st.is_dir = S_ISDIR(sb.st_mode) ? 1 : 0;
    st.size = (int64_t)sb.st_size;
#ifdef __APPLE__
    st.mtime_ns = (int64_t)sb.st_mtimespec.tv_sec * 1000000000LL + (int64_t)sb.st_mtimespec.tv_nsec;
#else
    st.mtime_ns = (int64_t)sb.st_mtim.tv_sec * 1000000000LL + (int64_t)sb.st_mtim.tv_nsec;
#endif
    return st;
}
static int rt_fs_list_dir(const char* path, RtFsList* out) {
    memset(out, 0, sizeof *out);
    DIR* d = opendir(path);
    if (!d) return 0;
    struct dirent* e;
    while ((e = readdir(d)) != NULL) {
        if (strcmp(e->d_name, ".") == 0 || strcmp(e->d_name, "..") == 0) continue;
        char full[4096];
        int nn = snprintf(full, sizeof full, "%s/%s", path, e->d_name);
        int is_dir = 0, is_link = 0;
        if (nn > 0 && nn < (int)sizeof full) {
            RtFsStat st = rt_fs_stat_raw(full, 0);
            is_dir = st.is_dir; is_link = st.is_link;
        }
        rt_fs_list_add(out, e->d_name, is_dir, is_link);
    }
    closedir(d);
    return 1;
}
static int rt_fs_mkdir_one(const char* path) { return mkdir(path, 0755) == 0; }
static int rt_fs_rmdir_one(const char* path) { return rmdir(path) == 0; }
static int rt_fs_unlink_one(const char* path) { return unlink(path) == 0; }
static int rt_fs_rename_raw(const char* a, const char* b) { return rename(a, b) == 0; }
#endif

static int rt_fs_is_sep(char c) { return c == '/' || c == '\\'; }

/* Windows drive prefix ("X:") length, or 0 on POSIX / non-drive paths. */
static int64_t rt_fs_drive_prefix(const unsigned char* d, int64_t len) {
#ifdef _WIN32
    if (len >= 2 && isalpha(d[0]) && d[1] == ':') return 2;
#else
    (void)d; (void)len;
#endif
    return 0;
}

static int rt_fs_canon_path(const char* in, char* out, size_t cap) {
#ifdef _WIN32
    char tmp[4096];
    DWORD n = GetFullPathNameA(in, (DWORD)sizeof tmp, tmp, NULL);
    if (n == 0 || n >= sizeof tmp) return 0;
    size_t len = strlen(tmp);
    while (len > 1 && rt_fs_is_sep(tmp[len - 1])) {
        if (len == 3 && tmp[1] == ':') break;
        len--;
    }
    if (len + 1 > cap) return 0;
    memcpy(out, tmp, len);
    out[len] = 0;
    return 1;
#else
    char joined[8192];
    if (in[0] == '/') {
        if (strlen(in) + 1 > sizeof joined) return 0;
        strcpy(joined, in);
    } else {
        char cwd[4096];
        if (!getcwd(cwd, sizeof cwd)) return 0;
        int n = snprintf(joined, sizeof joined, "%s/%s", cwd, in);
        if (n <= 0 || n >= (int)sizeof joined) return 0;
    }
    char* comps[2048];
    int nc = 0;
    char* p = joined;
    while (*p) {
        while (*p == '/') p++;
        if (!*p) break;
        char* start = p;
        while (*p && *p != '/') p++;
        if (*p) *p++ = 0;
        if (strcmp(start, ".") == 0) continue;
        if (strcmp(start, "..") == 0) { if (nc > 0) nc--; continue; }
        if (nc < 2048) comps[nc++] = start;
    }
    size_t pos = 0;
    if (pos + 1 >= cap) return 0;
    out[pos++] = '/';
    for (int i = 0; i < nc; i++) {
        size_t cl = strlen(comps[i]);
        if (pos + (i > 0 ? 1 : 0) + cl + 1 > cap) return 0;
        if (i > 0) out[pos++] = '/';
        memcpy(out + pos, comps[i], cl);
        pos += cl;
    }
    out[pos] = 0;
    return 1;
#endif
}

static int rt_fs_path_equal(const char* a, const char* b) {
    char ca[4096], cb[4096];
    if (!rt_fs_canon_path(a, ca, sizeof ca) || !rt_fs_canon_path(b, cb, sizeof cb)) return 0;
#ifdef _WIN32
    return _stricmp(ca, cb) == 0;
#else
    return strcmp(ca, cb) == 0;
#endif
}

static int rt_fs_path_within(const char* child, const char* parent) {
    char cc[4096], cp[4096];
    if (!rt_fs_canon_path(child, cc, sizeof cc) || !rt_fs_canon_path(parent, cp, sizeof cp)) return 0;
    size_t clen = strlen(cc), plen = strlen(cp);
#ifdef _WIN32
    if (_strnicmp(cc, cp, plen) != 0) return 0;
#else
    if (strncmp(cc, cp, plen) != 0) return 0;
#endif
    if (clen == plen) return 1;
    if (plen > 0 && (cp[plen - 1] == '/' || cp[plen - 1] == '\\')) return 1;
    return cc[plen] == '/' || cc[plen] == '\\';
}

static int rt_fs_same_file(const char* a, const char* b) {
    if (rt_fs_path_equal(a, b)) return 1;
#ifdef _WIN32
    HANDLE ha = CreateFileA(a, 0, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);
    if (ha == INVALID_HANDLE_VALUE) return 0;
    HANDLE hb = CreateFileA(b, 0, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);
    int same = 0;
    if (hb != INVALID_HANDLE_VALUE) {
        BY_HANDLE_FILE_INFORMATION ia, ib;
        if (GetFileInformationByHandle(ha, &ia) && GetFileInformationByHandle(hb, &ib)) {
            same = ia.dwVolumeSerialNumber == ib.dwVolumeSerialNumber &&
                   ia.nFileIndexHigh == ib.nFileIndexHigh && ia.nFileIndexLow == ib.nFileIndexLow;
        }
        CloseHandle(hb);
    }
    CloseHandle(ha);
    return same;
#else
    struct stat sa, sb;
    if (stat(a, &sa) != 0 || stat(b, &sb) != 0) return 0;
    return sa.st_dev == sb.st_dev && sa.st_ino == sb.st_ino;
#endif
}

static Str* rt_fs_join(int argc, Val* argv) {
    char* out = NULL; size_t len = 0, cap = 0;
    for (int i = 0; i < argc; i++) {
        if (argv[i].tag != T_STR || !argv[i].u.s) rt_die_msg("fs.join expects string arguments");
        Str* s = argv[i].u.s;
        if (s->len == 0) continue;
        if (len > 0 && !rt_fs_is_sep(out[len - 1]) && !rt_fs_is_sep((char)s->data[0]))
            rt_sb_append(&out, &len, &cap, "/", 1);
        for (int64_t k = 0; k < s->len; k++) {
            char c = (char)s->data[k];
            if (rt_fs_is_sep(c)) {
                if (len == 0 || out[len - 1] != '/')
                    rt_sb_append(&out, &len, &cap, "/", 1);
            } else {
                rt_sb_append(&out, &len, &cap, &c, 1);
            }
        }
    }
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return r;
}
static Str* rt_fs_basename(Str* s) {
    int64_t end = s->len;
    while (end > 1 && rt_fs_is_sep((char)s->data[end - 1])) end--;
    int64_t drive = rt_fs_drive_prefix(s->data, s->len);
    if (drive > 0) {
        int64_t rest = end - drive;
        if (rest <= 0) return rt_str_lit("", 0);
        int allsep = 1;
        for (int64_t k = drive; k < end; k++) if (!rt_fs_is_sep((char)s->data[k])) { allsep = 0; break; }
        if (allsep) return rt_str_lit("", 0);
    }
    if (end == 1 && rt_fs_is_sep((char)s->data[0])) return rt_str_lit("/", 1);
    int64_t start = end;
    while (start > drive && !rt_fs_is_sep((char)s->data[start - 1])) start--;
    Str* r = rt_str_new(end - start);
    if (end > start) memcpy(r->data, s->data + start, (size_t)(end - start));
    return r;
}
static Str* rt_fs_dirname(Str* s) {
    int64_t drive = rt_fs_drive_prefix(s->data, s->len);
    int64_t end = s->len;
    while (end > 1 && rt_fs_is_sep((char)s->data[end - 1])) {
        if (drive > 0 && end == drive + 1) break;
        end--;
    }
    if (drive > 0 && end <= drive) {
        Str* r0 = rt_str_new(drive);
        memcpy(r0->data, s->data, (size_t)drive);
        return r0;
    }
    int64_t i = end;
    while (i > 0 && !rt_fs_is_sep((char)s->data[i - 1])) i--;
    if (i == 0) {
        if (drive > 0) {
            Str* r0 = rt_str_new(drive);
            memcpy(r0->data, s->data, (size_t)drive);
            return r0;
        }
        return rt_str_lit(".", 1);
    }
    int64_t d = i;
    while (d > 1 && rt_fs_is_sep((char)s->data[d - 1])) d--;
    if (d == 0) d = 1;
    if (drive > 0 && d == drive) {
        /* Parent of "C:\a" is the drive root "C:\" (or "C:/" as written). */
        char sep = (char)s->data[drive];
        if (!rt_fs_is_sep(sep)) sep = '/';
        Str* r0 = rt_str_new(drive + 1);
        memcpy(r0->data, s->data, (size_t)drive);
        r0->data[drive] = sep;
        return r0;
    }
    Str* r = rt_str_new(d);
    if (d > 0) memcpy(r->data, s->data, (size_t)d);
    return r;
}
static Str* rt_fs_ext(Str* s) {
    int64_t end = s->len;
    while (end > 1 && rt_fs_is_sep((char)s->data[end - 1])) end--;
    int64_t start = end;
    while (start > 0 && !rt_fs_is_sep((char)s->data[start - 1])) start--;
    if (end <= start) return rt_str_lit("", 0);
    int all_dots = 1, has_dot = 0;
    for (int64_t i = start; i < end; i++) {
        if (s->data[i] != '.') all_dots = 0;
        if (s->data[i] == '.') has_dot = 1;
    }
    if (all_dots || !has_dot) return rt_str_lit("", 0);
    int64_t dot = -1;
    for (int64_t i = end - 1; i >= start; i--) { if (s->data[i] == '.') { dot = i; break; } }
    if (dot <= start) return rt_str_lit("", 0);
    int64_t n = end - dot;
    Str* r = rt_str_new(n);
    memcpy(r->data, s->data + dot, (size_t)n);
    return r;
}
static Str* rt_fs_abspath(Str* s) {
#ifdef _WIN32
    char buf[4096];
    DWORD n = GetFullPathNameA((const char*)s->data, sizeof buf, buf, NULL);
    if (n == 0 || n >= sizeof buf) rt_die_msg("fs.abspath: cannot resolve path");
    return rt_str_lit(buf, (int64_t)n);
#else
    char* rp = realpath((const char*)s->data, NULL);
    if (rp) {
        Str* r = rt_str_lit(rp, (int64_t)strlen(rp));
        free(rp);
        return r;
    }
    if (s->len > 0 && s->data[0] == '/') return rt_str_lit((const char*)s->data, s->len);
    char cwd[4096];
    if (!getcwd(cwd, sizeof cwd)) rt_die_msg("fs.abspath: cannot resolve path");
    Str* c = rt_str_lit(cwd, (int64_t)strlen(cwd));
    Val args[2];
    args[0] = rt_box_str(c); args[1] = rt_box_str(s);
    return rt_fs_join(2, args);
#endif
}
static int rt_fs_remove_rec(const char* path) {
    RtFsStat st = rt_fs_stat_raw(path, 0);
    if (!st.exists) return 0;
    if (st.is_link) {
#ifdef _WIN32
        if (rt_fs_unlink_one(path)) return 1;
        return rt_fs_rmdir_one(path);
#else
        return rt_fs_unlink_one(path);
#endif
    }
    if (st.is_dir) {
        RtFsList l;
        if (!rt_fs_list_dir(path, &l)) return 0;
        int ok = 1;
        for (int i = 0; i < l.n; i++) {
            char child[4096];
            int n = snprintf(child, sizeof child, "%s/%s", path, l.e[i].name);
            if (n <= 0 || n >= (int)sizeof child || !rt_fs_remove_rec(child)) ok = 0;
        }
        rt_fs_list_free(&l);
        if (!rt_fs_rmdir_one(path)) ok = 0;
        return ok;
    }
    return rt_fs_unlink_one(path);
}
static int rt_fs_copy_file_raw(const char* src, const char* dst) {
    if (rt_fs_same_file(src, dst)) return 0;
    FILE* in = fopen(src, "rb");
    if (!in) return 0;
    FILE* out = fopen(dst, "wb");
    if (!out) { fclose(in); return 0; }
    unsigned char buf[65536];
    size_t n;
    int ok = 1;
    while ((n = fread(buf, 1, sizeof buf, in)) > 0) {
        if (fwrite(buf, 1, n, out) != n) { ok = 0; break; }
    }
    if (ferror(in)) ok = 0;
    fclose(in);
    if (fclose(out) != 0) ok = 0;
    return ok;
}
static int rt_fs_copy_rec(const char* src, const char* dst) {
    if (rt_fs_same_file(src, dst)) return 0;
    RtFsStat st = rt_fs_stat_raw(src, 0);
    if (!st.exists) return 0;
    if (st.is_link) {
#ifdef _WIN32
        return 0;
#else
        char target[4096];
        ssize_t n = readlink(src, target, sizeof target - 1);
        if (n < 0) return 0;
        target[n] = 0;
        return symlink(target, dst) == 0;
#endif
    }
    if (st.is_dir) {
        RtFsStat dt = rt_fs_stat_raw(dst, 1);
        if (!dt.exists) {
            if (!rt_fs_mkdir_one(dst)) return 0;
        } else if (!dt.is_dir) {
            return 0;
        }
        RtFsList l;
        if (!rt_fs_list_dir(src, &l)) return 0;
        int ok = 1;
        for (int i = 0; i < l.n; i++) {
            char cs[4096], cd[4096];
            int a = snprintf(cs, sizeof cs, "%s/%s", src, l.e[i].name);
            int b = snprintf(cd, sizeof cd, "%s/%s", dst, l.e[i].name);
            if (a <= 0 || a >= (int)sizeof cs || b <= 0 || b >= (int)sizeof cd || !rt_fs_copy_rec(cs, cd)) ok = 0;
        }
        rt_fs_list_free(&l);
        return ok;
    }
    return rt_fs_copy_file_raw(src, dst);
}
static Val rt_fs_copy(Val srcv, Val dstv) {
    if (srcv.tag != T_STR || dstv.tag != T_STR) rt_die_msg("fs.copy expects string paths");
    Str* src = srcv.u.s; Str* dst = dstv.u.s;
    RtFsStat st = rt_fs_stat_raw((const char*)src->data, 0);
    if (!st.exists) return rt_box_bool(false);
    if (rt_fs_path_within((const char*)dst->data, (const char*)src->data)) {
        /* Never copy a file or directory onto itself or a directory into its
         * own subtree (which would recurse or truncate source files). */
        return rt_box_bool(false);
    }
    if (!st.is_dir && !st.is_link) {
        RtFsStat dt = rt_fs_stat_raw((const char*)dst->data, 1);
        if (dt.exists && dt.is_dir) {
            Str* base = rt_fs_basename(src);
            Val args[2];
            args[0] = rt_box_str(dst); args[1] = rt_box_str(base);
            Str* joined = rt_fs_join(2, args);
            return rt_box_bool(rt_fs_copy_rec((const char*)src->data, (const char*)joined->data));
        }
    }
    return rt_box_bool(rt_fs_copy_rec((const char*)src->data, (const char*)dst->data));
}
static Val rt_fs_makedirs(Val pv) {
    if (pv.tag != T_STR) rt_die_msg("fs.makedirs expects a string path");
    const char* path = (const char*)pv.u.s->data;
    char buf[4096];
    size_t n = strlen(path);
    if (n == 0 || n >= sizeof buf) return rt_box_bool(false);
    memcpy(buf, path, n + 1);
    for (size_t i = 1; i <= n; i++) {
        if (i == n || buf[i] == '/' || buf[i] == '\\') {
            char saved = buf[i];
            buf[i] = 0;
            size_t bl = strlen(buf);
            int is_root = (bl == 2 && buf[1] == ':') || (bl == 3 && buf[1] == ':' && (buf[2] == '/' || buf[2] == '\\')) || (!isalpha((unsigned char)buf[0]) && bl == 1 && (buf[0] == '/' || buf[0] == '\\'));
            if (bl > 0 && !is_root) {
                RtFsStat st = rt_fs_stat_raw(buf, 1);
                if (!st.exists) {
                    if (!rt_fs_mkdir_one(buf)) {
                        RtFsStat st2 = rt_fs_stat_raw(buf, 1);
                        if (!st2.exists || !st2.is_dir) { buf[i] = saved; return rt_box_bool(false); }
                    }
                } else if (!st.is_dir) {
                    buf[i] = saved;
                    return rt_box_bool(false);
                }
            }
            buf[i] = saved;
        }
    }
    RtFsStat st = rt_fs_stat_raw(path, 1);
    return rt_box_bool(st.exists && st.is_dir);
}

static void rt_fs_sanitize_prefix(char* out, size_t cap, Str* ps, const char* def) {
    if (!ps || ps->len == 0) { snprintf(out, cap, "%s", def); return; }
    size_t n = (size_t)(ps->len < (int64_t)cap - 1 ? ps->len : (int64_t)cap - 1);
    for (size_t i = 0; i < n; i++) {
        char c = (char)ps->data[i];
        out[i] = (c == '/' || c == '\\' || c == ':' || c == '*' || c == '?' || c == '"' || c == '<' || c == '>' || c == '|' || c < 0x20) ? '_' : c;
    }
    out[n] = 0;
}
static Str* rt_fs_temp_file(Val prefixv) {
    Str* ps = (prefixv.tag == T_STR) ? prefixv.u.s : NULL;
    char pfx[64];
    rt_fs_sanitize_prefix(pfx, sizeof pfx, ps, "lu_");
#ifdef _WIN32
    char tmpdir[2048], tmpname[2048];
    DWORD n = GetTempPathA(sizeof tmpdir, tmpdir);
    if (n == 0 || n >= sizeof tmpdir) rt_die_msg("fs.temp_file: cannot determine temp directory");
    if (GetTempFileNameA(tmpdir, pfx[0] ? pfx : "lu_", 0, tmpname) == 0) rt_die_msg("fs.temp_file: cannot create temp file");
    return rt_str_lit(tmpname, (int64_t)strlen(tmpname));
#else
    const char* dir = getenv("TMPDIR");
    if (!dir || !*dir) dir = "/tmp";
    char tmpl[4096];
    int n = snprintf(tmpl, sizeof tmpl, "%s/%sXXXXXX", dir, pfx);
    if (n <= 0 || n >= (int)sizeof tmpl) rt_die_msg("fs.temp_file: temp path too long");
    int fd = mkstemp(tmpl);
    if (fd < 0) rt_die_msg("fs.temp_file: cannot create temp file");
    close(fd);
    return rt_str_lit(tmpl, (int64_t)strlen(tmpl));
#endif
}
static Str* rt_fs_temp_dir(Val prefixv) {
    Str* ps = (prefixv.tag == T_STR) ? prefixv.u.s : NULL;
    char pfx[64];
    rt_fs_sanitize_prefix(pfx, sizeof pfx, ps, "lu_");
#ifdef _WIN32
    char tmpdir[2048], tmpname[2048];
    DWORD n = GetTempPathA(sizeof tmpdir, tmpdir);
    if (n == 0 || n >= sizeof tmpdir) rt_die_msg("fs.temp_dir: cannot determine temp directory");
    if (GetTempFileNameA(tmpdir, pfx[0] ? pfx : "lu_", 0, tmpname) == 0) rt_die_msg("fs.temp_dir: cannot create temp dir");
    DeleteFileA(tmpname);
    if (!CreateDirectoryA(tmpname, NULL)) rt_die_msg("fs.temp_dir: cannot create temp dir");
    return rt_str_lit(tmpname, (int64_t)strlen(tmpname));
#else
    const char* dir = getenv("TMPDIR");
    if (!dir || !*dir) dir = "/tmp";
    char tmpl[4096];
    int n = snprintf(tmpl, sizeof tmpl, "%s/%sXXXXXX", dir, pfx);
    if (n <= 0 || n >= (int)sizeof tmpl) rt_die_msg("fs.temp_dir: temp path too long");
    if (!mkdtemp(tmpl)) rt_die_msg("fs.temp_dir: cannot create temp dir");
    return rt_str_lit(tmpl, (int64_t)strlen(tmpl));
#endif
}
static Val rt_fs_atomic_write(Val pathv, Val contentv) {
    if (pathv.tag != T_STR) rt_die_msg("fs.atomic_write expects a string path");
    const char* path = (const char*)pathv.u.s->data;
    Str* data = rt_val_fmt(contentv);
    char tmp[4096];
    int n = snprintf(tmp, sizeof tmp, "%s.lutmp.%lu", path, (unsigned long)(rt_rand_next_raw() & 0xFFFFFF));
    if (n <= 0 || n >= (int)sizeof tmp) return rt_box_bool(false);
    FILE* f = fopen(tmp, "wb");
    if (!f) return rt_box_bool(false);
    size_t wrote = data->len ? fwrite(data->data, 1, (size_t)data->len, f) : 0;
    int cerr = fclose(f);
    if (wrote != (size_t)data->len || cerr != 0) { remove(tmp); return rt_box_bool(false); }
    if (!rt_fs_rename_raw(tmp, path)) { remove(tmp); return rt_box_bool(false); }
    return rt_box_bool(true);
}

/* sorted recursive snapshot used by fs.walk and the polling watcher */
typedef struct RtFsSnapEnt { char* path; int is_dir; int64_t size; int64_t mtime_ns; } RtFsSnapEnt;
typedef struct RtFsSnap { RtFsSnapEnt* e; int n, cap; } RtFsSnap;
static void rt_fs_snap_free(RtFsSnap* s) {
    for (int i = 0; i < s->n; i++) free(s->e[i].path);
    free(s->e);
    s->e = NULL; s->n = 0; s->cap = 0;
}
static void rt_fs_snap_add(RtFsSnap* s, const char* path, int is_dir, int64_t size, int64_t mtime_ns) {
    if (s->n == s->cap) {
        s->cap = s->cap ? s->cap * 2 : 32;
        s->e = (RtFsSnapEnt*)realloc(s->e, (size_t)s->cap * sizeof(RtFsSnapEnt));
        if (!s->e) rt_die_msg("out of memory");
    }
    s->e[s->n].path = (char*)malloc(strlen(path) + 1);
    if (!s->e[s->n].path) rt_die_msg("out of memory");
    strcpy(s->e[s->n].path, path);
    s->e[s->n].is_dir = is_dir; s->e[s->n].size = size; s->e[s->n].mtime_ns = mtime_ns;
    s->n++;
}
static void rt_fs_snap_walk(RtFsSnap* out, const char* root, const char* rel) {
    char dir[4096];
    int dn = rel[0] ? snprintf(dir, sizeof dir, "%s/%s", root, rel) : snprintf(dir, sizeof dir, "%s", root);
    if (dn <= 0 || dn >= (int)sizeof dir) return;
    RtFsList l;
    if (!rt_fs_list_dir(dir, &l)) return;
    for (int i = 0; i < l.n; i++) {
        char childrel[4096], full[4096];
        int cn = rel[0] ? snprintf(childrel, sizeof childrel, "%s/%s", rel, l.e[i].name) : snprintf(childrel, sizeof childrel, "%s", l.e[i].name);
        if (cn <= 0 || cn >= (int)sizeof childrel) continue;
        snprintf(full, sizeof full, "%s/%s", root, childrel);
        RtFsStat st = rt_fs_stat_raw(full, 0);
        rt_fs_snap_add(out, childrel, l.e[i].is_dir, st.size, st.mtime_ns);
        if (l.e[i].is_dir && !l.e[i].is_link) rt_fs_snap_walk(out, root, childrel);
    }
    rt_fs_list_free(&l);
}
static int rt_fs_snap_cmp(const void* a, const void* b) {
    return strcmp(((const RtFsSnapEnt*)a)->path, ((const RtFsSnapEnt*)b)->path);
}
static void rt_fs_snapshot(const char* root, RtFsSnap* out) {
    memset(out, 0, sizeof *out);
    rt_fs_snap_walk(out, root, "");
    if (out->n > 1) qsort(out->e, (size_t)out->n, sizeof(RtFsSnapEnt), rt_fs_snap_cmp);
}

static int rt_fs_name_cmp(const void* a, const void* b) {
    return strcmp(*(const char* const*)a, *(const char* const*)b);
}
static Val rt_fs_listdir(Val pv) {
    if (pv.tag != T_STR) rt_die_msg("fs.listdir expects a string path");
    RtFsList l;
    if (!rt_fs_list_dir((const char*)pv.u.s->data, &l)) rt_die_msg("fs.listdir: cannot open directory");
    char** names = (char**)malloc((size_t)(l.n ? l.n : 1) * sizeof(char*));
    if (!names) rt_die_msg("out of memory");
    for (int i = 0; i < l.n; i++) names[i] = l.e[i].name;
    if (l.n > 1) qsort(names, (size_t)l.n, sizeof(char*), rt_fs_name_cmp);
    Tbl* t = rt_tbl_new();
    for (int i = 0; i < l.n; i++) rt_tbl_set_i(t, i + 1, rt_box_str(rt_str_lit(names[i], (int64_t)strlen(names[i]))));
    free(names);
    rt_fs_list_free(&l);
    return rt_box_table(t);
}
static Val rt_fs_walk(Val pv) {
    if (pv.tag != T_STR) rt_die_msg("fs.walk expects a string path");
    RtFsStat st = rt_fs_stat_raw((const char*)pv.u.s->data, 1);
    if (!st.exists || !st.is_dir) rt_die_msg("fs.walk: not a directory");
    RtFsSnap snap;
    rt_fs_snapshot((const char*)pv.u.s->data, &snap);
    Tbl* t = rt_tbl_new();
    for (int i = 0; i < snap.n; i++) rt_tbl_set_i(t, i + 1, rt_box_str(rt_str_lit(snap.e[i].path, (int64_t)strlen(snap.e[i].path))));
    rt_fs_snap_free(&snap);
    return rt_box_table(t);
}
typedef struct RtFsWatcher { RtFsSnap snap; char* root; int closed; } RtFsWatcher;
static Val rt_box_watcher(RtFsWatcher* x) { Val v = rt_nil(); v.tag = T_WATCHER; v.u.p = x; return v; }
static RtFsWatcher* rt_unbox_watcher(Val v) {
    if (v.tag != T_WATCHER || !v.u.p) rt_die_msg("expected fs watcher");
    return (RtFsWatcher*)v.u.p;
}
static Val rt_fs_watch(Val dirv) {
    if (dirv.tag != T_STR || !dirv.u.s) rt_die_msg("fs.watch expects a string path");
    Str* dir = dirv.u.s;
    RtFsStat st = rt_fs_stat_raw((const char*)dir->data, 1);
    if (!st.exists || !st.is_dir) rt_die_msg("fs.watch: not a directory");
    RtFsWatcher* w = (RtFsWatcher*)gc_alloc(sizeof(RtFsWatcher));
    w->root = (char*)malloc((size_t)dir->len + 1);
    if (!w->root) rt_die_msg("out of memory");
    memcpy(w->root, dir->data, (size_t)dir->len + 1);
    rt_fs_snapshot(w->root, &w->snap);
    w->closed = 0;
    return rt_box_watcher(w);
}
static Val rt_fs_watch_poll(Val wv) {
    RtFsWatcher* w = rt_unbox_watcher(wv);
    if (w->closed) rt_die_msg("fs.watch_poll: watcher is closed");
    RtFsSnap now;
    rt_fs_snapshot(w->root, &now);
    Tbl* t = rt_tbl_new();
    int64_t idx = 1;
    int i = 0, j = 0;
    while (i < w->snap.n || j < now.n) {
        int cmp;
        if (i >= w->snap.n) cmp = 1;
        else if (j >= now.n) cmp = -1;
        else cmp = strcmp(w->snap.e[i].path, now.e[j].path);
        const char* kind = NULL;
        const char* path = NULL;
        if (cmp < 0) { kind = "deleted"; path = w->snap.e[i].path; i++; }
        else if (cmp > 0) { kind = "created"; path = now.e[j].path; j++; }
        else {
            if (w->snap.e[i].size != now.e[j].size || w->snap.e[i].mtime_ns != now.e[j].mtime_ns) { kind = "modified"; path = now.e[j].path; }
            i++; j++;
        }
        if (kind) {
            Tbl* ent = rt_tbl_new();
            rt_tbl_set(ent, rt_box_str(rt_str_lit("path", 4)), rt_box_str(rt_str_lit(path, (int64_t)strlen(path))));
            rt_tbl_set(ent, rt_box_str(rt_str_lit("kind", 4)), rt_box_str(rt_str_lit(kind, (int64_t)strlen(kind))));
            rt_tbl_set_i(t, idx++, rt_box_table(ent));
        }
    }
    rt_fs_snap_free(&w->snap);
    w->snap = now;
    return rt_box_table(t);
}
static void rt_fs_watch_close(Val wv) {
    RtFsWatcher* w = rt_unbox_watcher(wv);
    if (w->closed) return;
    rt_fs_snap_free(&w->snap);
    w->closed = 1;
}
static Val rt_fs_symlink(Val targetv, Val linkv) {
    if (targetv.tag != T_STR || linkv.tag != T_STR) rt_die_msg("fs.symlink expects string paths");
#ifdef _WIN32
    typedef BOOLEAN (WINAPI *RtCreateSymlinkFn)(LPCSTR, LPCSTR, DWORD);
    HMODULE k = GetModuleHandleA("kernel32.dll");
    RtCreateSymlinkFn fn = k ? (RtCreateSymlinkFn)(void*)GetProcAddress(k, "CreateSymbolicLinkA") : NULL;
    if (!fn) return rt_box_bool(false);
    DWORD flags = 0;
    RtFsStat tst = rt_fs_stat_raw((const char*)targetv.u.s->data, 1);
    if (tst.exists && tst.is_dir) flags = 1; /* SYMBOLIC_LINK_FLAG_DIRECTORY */
    return rt_box_bool(fn((const char*)linkv.u.s->data, (const char*)targetv.u.s->data, flags) != 0);
#else
    return rt_box_bool(symlink((const char*)targetv.u.s->data, (const char*)linkv.u.s->data) == 0);
#endif
}
static Val rt_fs_exists(Str* p) { RtFsStat st = rt_fs_stat_raw((const char*)p->data, 1); return rt_box_bool(st.exists); }
static Val rt_fs_is_file(Str* p) { RtFsStat st = rt_fs_stat_raw((const char*)p->data, 1); return rt_box_bool(st.exists && !st.is_dir); }
static Val rt_fs_is_dir(Str* p) { RtFsStat st = rt_fs_stat_raw((const char*)p->data, 1); return rt_box_bool(st.exists && st.is_dir); }
static Val rt_fs_is_symlink(Str* p) { RtFsStat st = rt_fs_stat_raw((const char*)p->data, 0); return rt_box_bool(st.exists && st.is_link); }
static Val rt_fs_size(Str* p) {
    RtFsStat st = rt_fs_stat_raw((const char*)p->data, 1);
    if (!st.exists) rt_die_msg("fs.size: path does not exist");
    return rt_box_int(st.size);
}
static Val rt_fs_mkdir(Str* p) {
    if (rt_fs_stat_raw((const char*)p->data, 1).exists) return rt_box_bool(false);
    return rt_box_bool(rt_fs_mkdir_one((const char*)p->data));
}
static Val rt_fs_remove(Val pv) {
    if (pv.tag != T_STR || !pv.u.s) rt_die_msg("fs.remove expects a string path");
    return rt_box_bool(rt_fs_remove_rec((const char*)pv.u.s->data));
}
static Val rt_fs_rename(Val a, Val b) {
    if (a.tag != T_STR || b.tag != T_STR) rt_die_msg("fs.rename expects string paths");
    return rt_box_bool(rt_fs_rename_raw((const char*)a.u.s->data, (const char*)b.u.s->data));
}
`
