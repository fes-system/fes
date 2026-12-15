/* SPDX-License-Identifier: BSD-3-Clause */
#include "selector.h"
#ifdef __UBOOT__
#include <linux/string.h>
#else
#include <string.h>
#endif

#define FDT_MAGIC      0xd00dfeedU
#define FDT_BEGIN_NODE 1U
#define FDT_END_NODE   2U
#define FDT_PROP       3U
#define FDT_NOP        4U
#define FDT_END        9U

static inline uint32_t be32(const uint8_t *p)
{
	return ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) |
	       ((uint32_t)p[2] << 8) | (uint32_t)p[3];
}

static uint32_t ieee_crc32(const uint8_t *data, size_t len)
{
	uint32_t crc = 0xffffffffU;
	for (size_t i = 0; i < len; i++) {
		crc ^= (uint32_t)data[i];
		for (unsigned b = 0; b < 8U; b++) {
			crc = (crc >> 1) ^ ((0U - (crc & 1U)) & 0xedb88320U);
		}
	}
	return ~crc;
}

static int parse_target_value(const char *s, size_t len, unsigned *out,
			      int allow_empty)
{
	if (len == 0 && allow_empty) {
		*out = FES_TARGET_NONE;
		return 0;
	}
	if (len == 5U && memcmp(s, "linux", 5U) == 0) {
		*out = FES_TARGET_LINUX;
		return 0;
	}
	if (len == 6U && memcmp(s, "tamago", 6U) == 0) {
		*out = FES_TARGET_TAMAGO;
		return 0;
	}
	return -1;
}

static void trim_span(const char *buf, size_t *start, size_t *end)
{
	while (*start < *end &&
	       (buf[*start] == ' ' || buf[*start] == '\t')) {
		(*start)++;
	}
	while (*end > *start &&
	       (buf[*end - 1U] == ' ' || buf[*end - 1U] == '\t')) {
		(*end)--;
	}
}

int fes_dualboot_parse_cfg(const char *buf, size_t len,
			   struct fes_dualboot_cfg *out)
{
	if (!out) {
		return -1;
	}
	out->valid = 0U;
	out->default_target = FES_TARGET_LINUX;
	out->next_target = FES_TARGET_NONE;

	if (!buf || len > FES_DUALBOOT_CFG_MAX_BYTES) {
		return -1;
	}
	for (size_t i = 0; i < len; i++) {
		unsigned char c = (unsigned char)buf[i];
		if ((c < 0x20U && c != '\n' && c != '\r' && c != '\t') ||
		    c >= 0x7fU) {
			return -1;
		}
	}

	unsigned seen_format = 0U, seen_default = 0U, seen_next = 0U;
	unsigned parsed_default = FES_TARGET_LINUX;
	unsigned parsed_next = FES_TARGET_NONE;

	size_t pos = 0;
	while (pos < len) {
		size_t line_end = pos;
		while (line_end < len && buf[line_end] != '\n') {
			line_end++;
		}
		size_t s = pos;
		size_t e = line_end;
		if (e > s && buf[e - 1U] == '\r') {
			e--;
		}
		pos = (line_end < len) ? (line_end + 1U) : len;

		trim_span(buf, &s, &e);
		if (s == e || buf[s] == '#') {
			continue;
		}
		size_t eq = s;
		while (eq < e && buf[eq] != '=') {
			eq++;
		}
		if (eq == e) {
			return -1;
		}
		size_t k_s = s, k_e = eq;
		size_t v_s = eq + 1U, v_e = e;
		trim_span(buf, &k_s, &k_e);
		trim_span(buf, &v_s, &v_e);
		size_t k_len = k_e - k_s;
		size_t v_len = v_e - v_s;

		if (k_len == 6U && memcmp(buf + k_s, "format", 6U) == 0) {
			if (seen_format || v_len != 1U || buf[v_s] != '1') {
				return -1;
			}
			seen_format = 1U;
		} else if (k_len == 7U &&
			   memcmp(buf + k_s, "default", 7U) == 0) {
			if (seen_default ||
			    parse_target_value(buf + v_s, v_len,
					       &parsed_default, 0) != 0) {
				return -1;
			}
			seen_default = 1U;
		} else if (k_len == 4U && memcmp(buf + k_s, "next", 4U) == 0) {
			if (seen_next ||
			    parse_target_value(buf + v_s, v_len,
					       &parsed_next, 1) != 0) {
				return -1;
			}
			seen_next = 1U;
		} else {
			return -1;
		}
	}

	if (!seen_format || !seen_default) {
		return -1;
	}
	out->valid = 1U;
	out->default_target = parsed_default;
	out->next_target = parsed_next;
	return 0;
}

static int append_bytes(char *out, size_t cap, size_t *pos, const char *s, size_t n)
{
	if (!out || !pos || (!s && n > 0U)) {
		return -1;
	}
	if (n > cap || *pos > cap - n) {
		return -1;
	}
	if (n > 0U) {
		memcpy(out + *pos, s, n);
		*pos += n;
	}
	return 0;
}

static int append_cstr(char *out, size_t cap, size_t *pos, const char *s)
{
	return append_bytes(out, cap, pos, s, strlen(s));
}

static const char *target_name(unsigned target, int allow_none)
{
	if (target == FES_TARGET_LINUX) {
		return "linux";
	}
	if (target == FES_TARGET_TAMAGO) {
		return "tamago";
	}
	if (target == FES_TARGET_NONE && allow_none) {
		return "";
	}
	return NULL;
}

int fes_dualboot_encode_cfg(const struct fes_dualboot_cfg *cfg,
			    char *out, size_t cap, size_t *out_len)
{
	if (!cfg || !out || !out_len) {
		return -1;
	}
	const char *def_s = target_name(cfg->default_target, 0);
	const char *next_s = target_name(cfg->next_target, 1);
	if (!def_s || !next_s) {
		return -1;
	}
	size_t pos = 0U;
	if (append_cstr(out, cap, &pos, "format=1\ndefault=") != 0 ||
	    append_cstr(out, cap, &pos, def_s) != 0 ||
	    append_cstr(out, cap, &pos, "\nnext=") != 0 ||
	    append_cstr(out, cap, &pos, next_s) != 0 ||
	    append_cstr(out, cap, &pos, "\n") != 0 ||
	    pos > FES_DUALBOOT_CFG_MAX_BYTES || pos >= cap) {
		return -1;
	}
	out[pos] = '\0';
	*out_len = pos;
	return 0;
}

static int is_lower_hex(const char *s, size_t len)
{
	for (size_t i = 0U; i < len; i++) {
		char c = s[i];
		if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
			return 0;
		}
	}
	return 1;
}

static int parse_trial_state(const char *s, size_t len, unsigned *out)
{
	if (len == 7U && memcmp(s, "pending", 7U) == 0) {
		*out = FES_TRIAL_PENDING;
		return 0;
	}
	if (len == 5U && memcmp(s, "armed", 5U) == 0) {
		*out = FES_TRIAL_ARMED;
		return 0;
	}
	if (len == 11U && memcmp(s, "rolled_back", 11U) == 0) {
		*out = FES_TRIAL_ROLLED_BACK;
		return 0;
	}
	return -1;
}

static const char *trial_state_name(unsigned state)
{
	if (state == FES_TRIAL_PENDING) {
		return "pending";
	}
	if (state == FES_TRIAL_ARMED) {
		return "armed";
	}
	if (state == FES_TRIAL_ROLLED_BACK) {
		return "rolled_back";
	}
	return NULL;
}

static int validate_trial_invariants(unsigned state, unsigned attempts, const char *sha)
{
	if (!trial_state_name(state) || attempts > FES_DUALBOOT_TRIAL_MAX_ATTEMPTS) {
		return -1;
	}
	if (state == FES_TRIAL_PENDING && attempts == 0U) {
		return -1;
	}
	if (state == FES_TRIAL_ROLLED_BACK && attempts != 0U) {
		return -1;
	}
	if (!sha) {
		return -1;
	}
	for (size_t i = 0U; i < 64U; i++) {
		char c = sha[i];
		if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
			return -1;
		}
	}
	if (sha[64] != '\0') {
		return -1;
	}
	return 0;
}

int fes_dualboot_parse_trial(const char *buf, size_t len,
			     struct fes_dualboot_trial *out)
{
	if (!out) {
		return -1;
	}
	memset(out, 0, sizeof(*out));
	if (!buf || len == 0U || len > FES_DUALBOOT_TRIAL_MAX_BYTES) {
		return -1;
	}
	for (size_t i = 0U; i < len; i++) {
		unsigned char c = (unsigned char)buf[i];
		if ((c < 0x20U && c != '\n' && c != '\r' && c != '\t') ||
		    c >= 0x7fU) {
			return -1;
		}
	}

	unsigned seen_format = 0U, seen_state = 0U, seen_attempts = 0U, seen_sha256 = 0U;
	unsigned parsed_state = FES_TRIAL_NONE;
	unsigned parsed_attempts = 0U;
	char parsed_sha[65];
	memset(parsed_sha, 0, sizeof(parsed_sha));

	size_t pos = 0U;
	while (pos < len) {
		size_t line_end = pos;
		while (line_end < len && buf[line_end] != '\n') {
			line_end++;
		}
		size_t s = pos;
		size_t e = line_end;
		if (e > s && buf[e - 1U] == '\r') {
			e--;
		}
		pos = (line_end < len) ? (line_end + 1U) : len;

		trim_span(buf, &s, &e);
		if (s == e || buf[s] == '#') {
			continue;
		}
		size_t eq = s;
		while (eq < e && buf[eq] != '=') {
			eq++;
		}
		if (eq == e) {
			return -1;
		}
		size_t k_s = s, k_e = eq;
		size_t v_s = eq + 1U, v_e = e;
		trim_span(buf, &k_s, &k_e);
		trim_span(buf, &v_s, &v_e);
		size_t k_len = k_e - k_s;
		size_t v_len = v_e - v_s;

		if (k_len == 6U && memcmp(buf + k_s, "format", 6U) == 0) {
			if (seen_format || v_len != 1U || buf[v_s] != '1') {
				return -1;
			}
			seen_format = 1U;
		} else if (k_len == 5U && memcmp(buf + k_s, "state", 5U) == 0) {
			if (seen_state ||
			    parse_trial_state(buf + v_s, v_len, &parsed_state) != 0) {
				return -1;
			}
			seen_state = 1U;
		} else if (k_len == 8U && memcmp(buf + k_s, "attempts", 8U) == 0) {
			if (seen_attempts || v_len != 1U ||
			    buf[v_s] < '0' ||
			    (unsigned)(buf[v_s] - '0') > FES_DUALBOOT_TRIAL_MAX_ATTEMPTS) {
				return -1;
			}
			parsed_attempts = (unsigned)(buf[v_s] - '0');
			seen_attempts = 1U;
		} else if (k_len == 6U && memcmp(buf + k_s, "sha256", 6U) == 0) {
			if (seen_sha256 || v_len != 64U ||
			    !is_lower_hex(buf + v_s, 64U)) {
				return -1;
			}
			memcpy(parsed_sha, buf + v_s, 64U);
			parsed_sha[64] = '\0';
			seen_sha256 = 1U;
		} else {
			return -1;
		}
	}

	if (!seen_format || !seen_state || !seen_attempts || !seen_sha256 ||
	    validate_trial_invariants(parsed_state, parsed_attempts, parsed_sha) != 0) {
		return -1;
	}
	out->valid = 1U;
	out->state = parsed_state;
	out->attempts = parsed_attempts;
	memcpy(out->sha256, parsed_sha, 65U);
	return 0;
}

int fes_dualboot_encode_trial(const struct fes_dualboot_trial *trial,
			      char *out, size_t cap, size_t *out_len)
{
	if (!trial || !out || !out_len ||
	    validate_trial_invariants(trial->state, trial->attempts,
				      trial->sha256) != 0) {
		return -1;
	}
	const char *state_s = trial_state_name(trial->state);
	char attempt_ch = (char)('0' + trial->attempts);
	size_t pos = 0U;
	if (append_cstr(out, cap, &pos, "format=1\nstate=") != 0 ||
	    append_cstr(out, cap, &pos, state_s) != 0 ||
	    append_cstr(out, cap, &pos, "\nattempts=") != 0 ||
	    append_bytes(out, cap, &pos, &attempt_ch, 1U) != 0 ||
	    append_cstr(out, cap, &pos, "\nsha256=") != 0 ||
	    append_bytes(out, cap, &pos, trial->sha256, 64U) != 0 ||
	    append_cstr(out, cap, &pos, "\n") != 0 ||
	    pos > FES_DUALBOOT_TRIAL_MAX_BYTES || pos >= cap) {
		return -1;
	}
	out[pos] = '\0';
	*out_len = pos;
	return 0;
}

void fes_dualboot_plan_tamago_boot(unsigned trial_present,
				   const struct fes_dualboot_trial *trial,
				   struct fes_dualboot_trial_plan *plan)
{
	if (!plan) {
		return;
	}
	struct fes_dualboot_trial in;
	int has_trial = (trial != NULL);
	if (has_trial) {
		in = *trial;
	}
	memset(plan, 0, sizeof(*plan));
	if (!trial_present) {
		plan->action = FES_TRIAL_ACT_NORMAL;
		return;
	}
	if (!has_trial || !in.valid ||
	    validate_trial_invariants(in.state, in.attempts, in.sha256) != 0) {
		plan->action = FES_TRIAL_ACT_ROLLBACK;
		return;
	}
	if (in.state == FES_TRIAL_ROLLED_BACK) {
		plan->action = FES_TRIAL_ACT_BOOT_BACKUP;
		return;
	}
	if ((in.state == FES_TRIAL_PENDING || in.state == FES_TRIAL_ARMED) &&
	    in.attempts > 0U) {
		plan->action = FES_TRIAL_ACT_ARM_AND_BOOT;
		plan->write_trial = 1U;
		plan->next_trial = in;
		plan->next_trial.valid = 1U;
		plan->next_trial.state = FES_TRIAL_ARMED;
		plan->next_trial.attempts = in.attempts - 1U;
		return;
	}
	plan->action = FES_TRIAL_ACT_ROLLBACK;
	plan->write_trial = 1U;
	plan->next_trial = in;
	plan->next_trial.valid = 1U;
	plan->next_trial.state = FES_TRIAL_ROLLED_BACK;
	plan->next_trial.attempts = 0U;
}

unsigned fes_dualboot_choose_target(const struct fes_dualboot_cfg *cfg,
				    unsigned cold_ready, char uart_key)
{
	unsigned chosen = FES_TARGET_LINUX;
	if (uart_key == 'l' || uart_key == 'L') {
		return FES_TARGET_LINUX;
	}
	if (uart_key == 't' || uart_key == 'T') {
		return (cold_ready == 1U) ? FES_TARGET_TAMAGO :
					    FES_TARGET_LINUX;
	}
	if (cfg && cfg->valid) {
		chosen = (cfg->next_target != FES_TARGET_NONE) ?
				 cfg->next_target :
				 cfg->default_target;
	}
	if (chosen == FES_TARGET_TAMAGO && cold_ready != 1U) {
		return FES_TARGET_LINUX;
	}
	return (chosen == FES_TARGET_TAMAGO) ? FES_TARGET_TAMAGO :
					       FES_TARGET_LINUX;
}

struct fit_image_info {
	int present;
	int has_data_inline;
	size_t data_off;
	size_t data_size;
	int has_data_pos;
	uint32_t data_pos;
	int has_data_offset;
	uint32_t data_offset;
	uint32_t ext_size;
	int has_ext_size;
	int has_load;
	uint64_t load;
	int has_hash_algo;
	int hash_is_crc32;
	int has_hash_val;
	uint32_t hash_val;
};

static int str_list_contains(const uint8_t *prop, uint32_t len, const char *needle)
{
	size_t nlen = strlen(needle);
	uint32_t i = 0;
	while (i < len) {
		uint32_t start = i;
		while (i < len && prop[i] != '\0') {
			i++;
		}
		if (i == len) {
			return 0; /* non-NUL-terminated string property */
		}
		if ((size_t)(i - start) == nlen &&
		    memcmp(prop + start, needle, nlen) == 0) {
			return 1;
		}
		i++;
	}
	return 0;
}

static int str_equals_prop(const uint8_t *prop, uint32_t len, const char *want)
{
	size_t wlen = strlen(want);
	return len == wlen + 1U && prop[wlen] == '\0' &&
	       memcmp(prop, want, wlen) == 0;
}

static int cstr_bounded_len(const uint8_t *buf, size_t max_len, size_t *out_len)
{
	for (size_t i = 0; i < max_len; i++) {
		if (buf[i] == '\0') {
			*out_len = i;
			return 0;
		}
	}
	return -1;
}

static int fdt_prop_name(const uint8_t *strings, size_t strings_len,
			 uint32_t nameoff, const char **out_name)
{
	if (nameoff >= strings_len) {
		return -1;
	}
	size_t slen = 0;
	if (cstr_bounded_len(strings + nameoff, strings_len - nameoff, &slen) != 0) {
		return -1;
	}
	*out_name = (const char *)(strings + nameoff);
	return 0;
}

static int resolve_and_check_image(const uint8_t *fit, size_t fit_len,
				   size_t aligned_totalsize,
				   const struct fit_image_info *img,
				   uint64_t expected_load, int require_load,
				   uint64_t *out_off, uint64_t *out_size)
{
	if (!img->present || !img->has_hash_algo || !img->hash_is_crc32 ||
	    !img->has_hash_val) {
		return -1;
	}
	if (require_load && (!img->has_load || img->load != expected_load)) {
		return -1;
	}
	size_t off = 0, sz = 0;
	if (img->has_data_inline) {
		off = img->data_off;
		sz = img->data_size;
	} else if (img->has_data_pos && img->has_ext_size) {
		off = img->data_pos;
		sz = img->ext_size;
	} else if (img->has_data_offset && img->has_ext_size) {
		if (img->data_offset > fit_len ||
		    aligned_totalsize > fit_len - img->data_offset) {
			return -1;
		}
		off = aligned_totalsize + img->data_offset;
		sz = img->ext_size;
	} else {
		return -1;
	}
	if (sz == 0 || off > fit_len || sz > fit_len - off) {
		return -1;
	}
	if (ieee_crc32(fit + off, sz) != img->hash_val) {
		return -1;
	}
	*out_off = (uint64_t)off;
	*out_size = (uint64_t)sz;
	return 0;
}

int fes_dualboot_parse_fit(const uint8_t *fit, size_t fit_len,
			   uint64_t fit_phys, unsigned mode,
			   struct fes_dualboot_exec_req *out)
{
	if (!fit || !out || fit_len < 40U || fit_len > (16U << 20)) {
		return -1;
	}
	if (mode != FES_DUALBOOT_MODE_LINUX &&
	    mode != FES_DUALBOOT_MODE_TAMAGO) {
		return -1;
	}
	memset(out, 0, sizeof(*out));

	if (be32(fit + 0U) != FDT_MAGIC) {
		return -1;
	}
	uint32_t totalsize = be32(fit + 4U);
	uint32_t off_struct = be32(fit + 8U);
	uint32_t off_strings = be32(fit + 12U);
	uint32_t size_strings = be32(fit + 32U);
	uint32_t size_struct = be32(fit + 36U);
	if (totalsize < 40U || totalsize > fit_len ||
	    (off_struct & 3U) != 0 || off_struct < 40U ||
	    off_struct > totalsize || size_struct > totalsize - off_struct ||
	    off_strings < 40U || off_strings > totalsize ||
	    size_strings > totalsize - off_strings) {
		return -1;
	}

	const uint8_t *dt = fit + off_struct;
	const uint8_t *dt_end = dt + size_struct;
	const uint8_t *strings = fit + off_strings;

	/* Track structural context by depth. */
	enum {
		CTX_NONE = 0,
		CTX_IMAGES = 1,
		CTX_IMG_ATF = 2,
		CTX_IMG_UBOOT = 3,
		CTX_IMG_FDT = 4,
		CTX_IMG_ENTRY = 5,
		CTX_HASH = 6,
		CTX_CONFIGS = 7,
		CTX_CFG_BOARD0 = 8
	};
	struct fit_image_info imgs[4]; /* 0=atf, 1=uboot, 2=fdt-0, 3=fes-entry */
	memset(imgs, 0, sizeof(imgs));

	int cfg_default_ok = 1;
	int board0_seen = 0;
	int cfg_firmware_atf = 0;
	int cfg_fdt_fdt0 = 0;
	int cfg_loadables_uboot = 0;
	int cfg_loadables_entry = 0;
	int has_chain = 0, has_atf_sha = 0, has_atf_size = 0;
	int has_entry_sha = 0, has_entry_size = 0, has_fw_ocram = 0;
	uint32_t meta_atf_size = 0, meta_entry_size = 0, meta_fw_ocram = 0;
	uint8_t meta_chain[32], meta_atf_sha[32], meta_entry_sha[32];
	memset(meta_chain, 0, 32U);
	memset(meta_atf_sha, 0, 32U);
	memset(meta_entry_sha, 0, 32U);

	int ctx_stack[16];
	int img_stack[16];
	for (unsigned i = 0; i < 16U; i++) {
		ctx_stack[i] = CTX_NONE;
		img_stack[i] = -1;
	}
	int depth = -1;
	int saw_end = 0;

	while (dt + 4 <= dt_end) {
		uint32_t tag = be32(dt);
		dt += 4;
		if (tag == FDT_NOP) {
			continue;
		}
		if (tag == FDT_END) {
			saw_end = 1;
			break;
		}
		if (tag == FDT_BEGIN_NODE) {
			size_t nlen = 0;
			if (cstr_bounded_len(dt, (size_t)(dt_end - dt), &nlen) != 0) {
				return -1;
			}
			const char *name = (const char *)dt;
			size_t adv = (nlen + 1U + 3U) & ~3U;
			if ((size_t)(dt_end - dt) < adv) {
				return -1;
			}
			dt += adv;
			if (depth >= 15) {
				return -1;
			}
			int parent_ctx = (depth >= 0) ? ctx_stack[depth] : CTX_NONE;
			int parent_img = (depth >= 0) ? img_stack[depth] : -1;
			depth++;
			int new_ctx = CTX_NONE;
			int new_img = -1;
			if (depth == 1 && strcmp(name, "images") == 0) {
				new_ctx = CTX_IMAGES;
			} else if (depth == 1 &&
				   strcmp(name, "configurations") == 0) {
				new_ctx = CTX_CONFIGS;
			} else if (depth == 2 && parent_ctx == CTX_IMAGES) {
				if (strcmp(name, "atf") == 0) {
					new_ctx = CTX_IMG_ATF;
					new_img = 0;
				} else if (strcmp(name, "uboot") == 0) {
					new_ctx = CTX_IMG_UBOOT;
					new_img = 1;
				} else if (strcmp(name, "fdt-0") == 0) {
					new_ctx = CTX_IMG_FDT;
					new_img = 2;
				} else if (strcmp(name, "fes-entry") == 0) {
					new_ctx = CTX_IMG_ENTRY;
					new_img = 3;
				}
				if (new_img >= 0) {
					imgs[new_img].present = 1;
				}
			} else if (depth == 3 && parent_img >= 0 &&
				   (strcmp(name, "hash") == 0 ||
				    strncmp(name, "hash@", 5) == 0 ||
				    strncmp(name, "hash-", 5) == 0)) {
				new_ctx = CTX_HASH;
				new_img = parent_img;
			} else if (depth == 2 && parent_ctx == CTX_CONFIGS &&
				   strcmp(name, "board-0") == 0) {
				new_ctx = CTX_CFG_BOARD0;
				board0_seen = 1;
			}
			ctx_stack[depth] = new_ctx;
			img_stack[depth] = new_img;
		} else if (tag == FDT_END_NODE) {
			if (depth < 0) {
				return -1;
			}
			depth--;
		} else if (tag == FDT_PROP) {
			if (dt + 8 > dt_end) {
				return -1;
			}
			uint32_t plen = be32(dt);
			uint32_t nameoff = be32(dt + 4U);
			dt += 8;
			size_t adv = ((size_t)plen + 3U) & ~3U;
			if (adv < plen || (size_t)(dt_end - dt) < adv) {
				return -1;
			}
			const uint8_t *pdata = dt;
			size_t p_file_off = (size_t)(pdata - fit);
			dt += adv;

			if (depth < 0) {
				return -1;
			}
			const char *pname = NULL;
			if (fdt_prop_name(strings, size_strings, nameoff,
					  &pname) != 0) {
				return -1;
			}
			int cur_ctx = ctx_stack[depth];
			int cur_img = img_stack[depth];
			if ((cur_ctx == CTX_IMG_ATF || cur_ctx == CTX_IMG_UBOOT ||
			     cur_ctx == CTX_IMG_FDT || cur_ctx == CTX_IMG_ENTRY) &&
			    cur_img >= 0) {
				struct fit_image_info *info = &imgs[cur_img];
				if (strcmp(pname, "data") == 0) {
					info->has_data_inline = 1;
					info->data_off = p_file_off;
					info->data_size = plen;
				} else if (strcmp(pname, "data-position") == 0 &&
					   plen == 4U) {
					info->has_data_pos = 1;
					info->data_pos = be32(pdata);
				} else if (strcmp(pname, "data-offset") == 0 &&
					   plen == 4U) {
					info->has_data_offset = 1;
					info->data_offset = be32(pdata);
				} else if (strcmp(pname, "data-size") == 0 &&
					   plen == 4U) {
					info->has_ext_size = 1;
					info->ext_size = be32(pdata);
				} else if (strcmp(pname, "load") == 0) {
					if (plen == 4U) {
						info->has_load = 1;
						info->load = be32(pdata);
					} else if (plen == 8U) {
						info->has_load = 1;
						info->load =
							((uint64_t)be32(pdata) << 32) |
							be32(pdata + 4U);
					}
				}
			} else if (cur_ctx == CTX_HASH && cur_img >= 0) {
				struct fit_image_info *info = &imgs[cur_img];
				if (strcmp(pname, "algo") == 0) {
					info->has_hash_algo = 1;
					info->hash_is_crc32 =
						str_equals_prop(pdata, plen, "crc32");
				} else if (strcmp(pname, "value") == 0 &&
					   plen == 4U) {
					info->has_hash_val = 1;
					info->hash_val = be32(pdata);
				}
			} else if (cur_ctx == CTX_CONFIGS) {
				if (strcmp(pname, "default") == 0) {
					cfg_default_ok =
						str_equals_prop(pdata, plen, "board-0");
				}
			} else if (cur_ctx == CTX_CFG_BOARD0) {
				if (strcmp(pname, "firmware") == 0) {
					cfg_firmware_atf =
						str_equals_prop(pdata, plen, "atf");
				} else if (strcmp(pname, "fdt") == 0) {
					cfg_fdt_fdt0 =
						str_equals_prop(pdata, plen, "fdt-0");
				} else if (strcmp(pname, "loadables") == 0) {
					cfg_loadables_uboot = str_list_contains(
						pdata, plen, "uboot");
					cfg_loadables_entry = str_list_contains(
						pdata, plen, "fes-entry");
				} else if (strcmp(pname, "fes,cold-chain") == 0 &&
					   plen == 32U) {
					memcpy(meta_chain, pdata, 32U);
					has_chain = 1;
				} else if (strcmp(pname, "fes,atf-sha256") == 0 &&
					   plen == 32U) {
					memcpy(meta_atf_sha, pdata, 32U);
					has_atf_sha = 1;
				} else if (strcmp(pname, "fes,atf-size") == 0 &&
					   plen == 4U) {
					meta_atf_size = be32(pdata);
					has_atf_size = 1;
				} else if (strcmp(pname, "fes,entry-sha256") == 0 &&
					   plen == 32U) {
					memcpy(meta_entry_sha, pdata, 32U);
					has_entry_sha = 1;
				} else if (strcmp(pname, "fes,entry-size") == 0 &&
					   plen == 4U) {
					meta_entry_size = be32(pdata);
					has_entry_size = 1;
				} else if (strcmp(pname, "fes,firmware-ocram") == 0 &&
					   plen == 4U) {
					meta_fw_ocram = be32(pdata);
					has_fw_ocram = 1;
				}
			}
		} else {
			return -1;
		}
	}
	if (!saw_end || depth != -1) {
		return -1;
	}
	if (!board0_seen || !cfg_default_ok || !cfg_firmware_atf ||
	    !cfg_fdt_fdt0 || !cfg_loadables_uboot) {
		return -1;
	}

	size_t aligned_total = ((size_t)totalsize + 3U) & ~3U;
	uint64_t atf_off = 0, atf_sz = 0;
	uint64_t uboot_off = 0, uboot_sz = 0;
	uint64_t fdt_off = 0, fdt_sz = 0;
	if (resolve_and_check_image(fit, fit_len, aligned_total, &imgs[0],
				    FES_DUALBOOT_ATF_ADDR, 1, &atf_off, &atf_sz) != 0 ||
	    resolve_and_check_image(fit, fit_len, aligned_total, &imgs[1],
				    FES_DUALBOOT_UBOOT_ADDR, 1, &uboot_off, &uboot_sz) != 0 ||
	    resolve_and_check_image(fit, fit_len, aligned_total, &imgs[2],
				    0ULL, 0, &fdt_off, &fdt_sz) != 0) {
		return -1;
	}

	out->magic = FES_DUALBOOT_MAGIC;
	out->version = FES_DUALBOOT_ABI_VERSION;
	out->mode = mode;
	out->atf_src = fit_phys + atf_off;
	out->atf_size = atf_sz;
	out->uboot_src = fit_phys + uboot_off;
	out->uboot_size = uboot_sz;
	out->fdt_src = fit_phys + fdt_off;
	out->fdt_size = fdt_sz;

	if (mode == FES_DUALBOOT_MODE_TAMAGO) {
		uint64_t entry_off = 0, entry_sz = 0;
		if (!cfg_loadables_entry || !has_chain || !has_atf_sha ||
		    !has_atf_size || !has_entry_sha || !has_entry_size ||
		    !has_fw_ocram || meta_fw_ocram > 1U) {
			return -1;
		}
		if (resolve_and_check_image(fit, fit_len, aligned_total, &imgs[3],
					    FES_DUALBOOT_ENTRY_ADDR, 1,
					    &entry_off, &entry_sz) != 0) {
			return -1;
		}
		if ((uint64_t)meta_atf_size != atf_sz ||
		    (uint64_t)meta_entry_size != entry_sz) {
			return -1;
		}
		out->firmware_ocram = meta_fw_ocram;
		out->entry_src = fit_phys + entry_off;
		out->entry_size = entry_sz;
		memcpy(out->cold_chain, meta_chain, 32U);
		memcpy(out->atf_sha256, meta_atf_sha, 32U);
		memcpy(out->entry_sha256, meta_entry_sha, 32U);
	}
	return 0;
}
