// SPDX-License-Identifier: GPL-2.0-only
/* PID 1 of the test machine. "part=driver" tests the driver's own rules,
 * "part=setup" runs the real installer with the card's approval file. */
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mount.h>
#include <sys/reboot.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>

#define DEV "/dev/fes-flash-setup"
#define STUB "/sys/module/fes_flash_stub/parameters/"
static char line[2048], old[4096], new[4096], buf[4096];
static int fails, total;

static int load(const char *file, const char *args)
{
	int fd = open(file, O_RDONLY), r = syscall(SYS_finit_module, fd, args, 0) ? -errno : 0;
	close(fd);
	return r;
}
static int unload(void) { return syscall(SYS_delete_module, "fes_flash_setup", O_NONBLOCK) ? -errno : 0; }
static void put(const char *name, const char *text)
{
	char path[128];
	snprintf(path, sizeof(path), STUB "%s", name);
	int fd = open(path, O_WRONLY);
	if (fd < 0 || write(fd, text, strlen(text)) < 0) printf("FAIL cannot set %s\n", name), fails++;
	close(fd);
}
static int get(const char *name)
{
	char path[128], b[64] = {0};
	snprintf(path, sizeof(path), STUB "%s", name);
	int fd = open(path, O_RDONLY);
	if (fd < 0 || read(fd, b, 63) < 1) return -999;
	close(fd);
	return atoi(b);
}
static void check(const char *what, int ok)
{
	total++;
	fails += !ok;
	printf("%s %s (errno %d)\n", ok ? "PASS" : "FAIL", what, errno);
}
static int wr(int fd, long at, const void *data, size_t size) { errno = 0; return pwrite(fd, data, size, at) == (ssize_t)size ? 0 : -errno; }
static void set_fault(const char *f, const char *cmd, const char *times)
{
	put("n", "0,0,0,0,0,0,0"); put("fault", f); put("fcmd", cmd); put("fat", "1"); put("ftimes", times);
}
static char *arg(const char *key)
{
	static char out[8][64]; static int i;
	char *p = strstr(line, key);
	char *o = out[i++ % 8];
	*o = 0;
	if (p) sscanf(p + strlen(key), "%63[^ \n]", o);
	return o;
}
static void show(const char *what, const char *path)
{
	int fd = open(path, O_RDONLY), n;
	printf("%s: ", what);
	while (fd >= 0 && (n = read(fd, buf, sizeof(buf))) > 0) fwrite(buf, 1, n, stdout);
	printf("\n");
	close(fd);
}

static void driver(void)
{
	/* one block that the change touches, and one that it does not */
	long in = strtol(arg("block="), 0, 0), out = strtol(arg("outside="), 0, 0);
	int f = open("/old.bin", O_RDONLY); read(f, old, 4096); close(f);
	f = open("/new.bin", O_RDONLY); read(f, new, 4096); close(f);
	check("the real driver refuses to load without the service layer", load("/real.ko", "") == -517 /* EPROBE_DEFER */);
	check("driver loads", load("/share/fes_flash_setup.ko", "") == 0);
	int fd = open(DEV, O_RDWR);
	check("opens", fd >= 0);
	check("a second open is refused", open(DEV, O_RDONLY) < 0 && errno == EBUSY);
	check("reads a block", pread(fd, buf, 4096, in) == 4096 && !memcmp(buf, old, 4096));
	check("odd reads are refused", pread(fd, buf, 512, in) < 0 && pread(fd, buf, 4096, in + 512) < 0 && pread(fd, buf, 4096, 1L << 24) == 0);
	memcpy(buf, new, 4096); buf[17] ^= 1;
	check("one wrong bit is refused", wr(fd, in, buf, 4096) == -EPERM);
	check("our data in another place is refused", wr(fd, out, new, 4096) == -EPERM && wr(fd, in + 4096, new, 4096) == -EPERM);
	memset(buf, 0xff, 4096);
	check("a plain erase is refused", wr(fd, in, buf, 4096) == -EPERM);
	long head = strtol(arg("header="), 0, 0);
	static char first[4096];
	check("nothing was changed yet", get("changes") == 0);
	check("the first block of a copy can be made blank", pread(fd, first, 4096, head) == 4096 && wr(fd, head, buf, 4096) == 0);
	check("and comes back", wr(fd, head, first, 4096) == 0 && pread(fd, buf, 4096, head) == 4096 && !memcmp(buf, first, 4096));
	int before = get("changes");
	check("odd writes are refused", wr(fd, in, new, 512) == -EINVAL && wr(fd, in + 1, new, 4096) == -EINVAL && wr(fd, 1L << 24, new, 4096) == -EINVAL);
	check("nothing was changed so far", get("changes") == before);
	check("writes our block", wr(fd, in, new, 4096) == 0 && get("changes") == before + 2);
	check("and it is there", pread(fd, buf, 4096, in) == 4096 && !memcmp(buf, new, 4096));
	check("the same again does nothing", wr(fd, in, new, 4096) == 0 && get("changes") == before + 2);
	check("puts the factory block back", wr(fd, in, old, 4096) == 0 && pread(fd, buf, 4096, in) == 4096 && !memcmp(buf, old, 4096));
	/* `out` holds something that the table doesn't know. */
	static char seen[4096], ours[4096];
	check("reads unknown contents", pread(fd, seen, 4096, out) == 4096);
	memcpy(ours, seen, 4096); ours[5] ^= 1;
	check("unknown contents in another place are refused", wr(fd, in, seen, 4096) == -EPERM);
	check("the same unknown contents change nothing", wr(fd, out, seen, 4096) == 0);
	check("unknown contents give way to ours", wr(fd, out, ours, 4096) == 0);
	check("and come back", wr(fd, out, seen, 4096) == 0 && pread(fd, buf, 4096, out) == 4096 && !memcmp(buf, seen, 4096));
	buf[9] ^= 1;
	check("but not with another bit", wr(fd, out, buf, 4096) == -EPERM);
	check("ours again", wr(fd, out, ours, 4096) == 0);
	set_fault("6", "5", "1"); check("a wrong bit in the flash is found", wr(fd, in, new, 4096) == -EILSEQ);
	set_fault("5", "4", "1"); check("an erase that does nothing is found", wr(fd, in, old, 4096) == -EILSEQ);
	set_fault("5", "5", "1"); check("a write that does nothing is found", wr(fd, in, new, 4096) == -EILSEQ);
	set_fault("2", "4", "1"); check("a refused erase is reported", wr(fd, in, new, 4096) == -EREMOTEIO);
	set_fault("1", "5", "1"); check("a full mailbox is reported", wr(fd, in, new, 4096) == -EBUSY);
	set_fault("4", "3", "1"); check("a short read is an error", pread(fd, buf, 4096, in) < 0 && errno == ENODATA);
	set_fault("5", "3", "1"); check("a read without data is an error", pread(fd, buf, 4096, in) < 0 && errno == ENODATA);
	set_fault("0", "0", "1"); check("and it works again afterwards", wr(fd, in, old, 4096) == 0);
	check("no unload while open", unload() < 0);
	close(fd);
	check("closing lets go of the flash", get("is_open") == 0);
	check("unloads and frees the channel", unload() == 0 && get("held") == 0);
	check("loads again", load("/share/fes_flash_setup.ko", "") == 0);
	set_fault("2", "2", "1"); check("a refused chip select: no open, flash let go", open(DEV, O_RDWR) < 0 && get("is_open") == 0);
	set_fault("0", "0", "1"); fd = open(DEV, O_RDWR);
	check("a new driver has forgotten the unknown contents", wr(fd, out, seen, 4096) == -EPERM);
	set_fault("3", "4", "1"); check("no reply to an erase", wr(fd, in, new, 4096) == -ETIMEDOUT);
	int sent = get("changes");
	set_fault("0", "0", "1");
	check("after that nothing is sent any more", wr(fd, in, new, 4096) < 0 && pread(fd, buf, 4096, 0) < 0 && get("changes") == sent);
	close(fd);
	check("no new open, no unload", open(DEV, O_RDWR) < 0 && unload() < 0);
	check("no rule was broken", get("bad") == 0);
}

/* The setup page's port, 80, in the kernel's list of listening sockets. */
static int page_open(void)
{
	static char text[1 << 16];
	const char *lists[] = {"/proc/net/tcp", "/proc/net/tcp6"};
	for (int i = 0; i < 2; i++) {
		int fd = open(lists[i], O_RDONLY), n = fd < 0 ? 0 : read(fd, text, sizeof(text) - 1);
		if (fd >= 0) close(fd);
		text[n > 0 ? n : 0] = 0;
		if (strstr(text, ":0050 00000000:0000 0A") || strstr(text, ":0050 00000000000000000000000000000000:0000 0A")) return 1;
	}
	return 0;
}

static void setup(void)
{
	char args[8][64];
	const char *names[] = {"cut", "cut_point", "fault", "fcmd", "fat", "ftimes"};
	int i, status = -1;
	for (i = 0; i < 6; i++) {
		snprintf(args[i], 64, " %s=", names[i]);
		char *v = arg(args[i]);
		if (*v) put(names[i], v);
	}
	if (mount("/dev/vda", "/card", "vfat", 0, "")) { printf("FAIL no card (errno %d)\n", errno); fails++; return; }
	const char *broken = arg("broken="), *program = "/fes-flash-setup";
	if (!strcmp(broken, "no-module")) { truncate("/share/fes_flash_setup.ko", 100); }
	if (!strcmp(broken, "no-program")) program = "/nothing";
	if (!strcmp(broken, "crash")) program = "/crash/fes-flash-setup";
	if (!strcmp(broken, "hang")) program = "/hang/fes-flash-setup";
	/* Another kernel's build ID, none in the kernel, none in the image. */
	if (!strcmp(broken, "other-kernel")) { int fd = open("/share/kernel-notes.sha256", O_WRONLY); if (write(fd, "0000", 4) != 4) fails++; close(fd); }
	if (!strcmp(broken, "no-build-id") && mount("/light", "/sys/kernel", 0, MS_BIND, 0)) { printf("FAIL no bind\n"); fails++; }
	if (!strcmp(broken, "no-record")) unlink("/share/kernel-notes.sha256");
	if (!strcmp(broken, "no-data")) unlink("/share/manifest.json");
	if (!strcmp(broken, "no-reply")) { put("fcmd", "3"); put("fat", "2"); put("fault", "3"); }
	/* The bootstrap's record of this start. */
	const char *ticket = arg("ticket=");
	if (strcmp(ticket, "missing")) {
		char id[40] = {0};
		int fd = open("/proc/sys/kernel/random/boot_id", O_RDONLY); read(fd, id, 36); close(fd);
		if (!strcmp(ticket, "stale")) id[0] = id[0] == '0' ? '1' : '0';
		FILE *f = fopen("/run/boot.json", "w");
		fprintf(f, "{\"boot_id\":\"%s\",\"image_sha256\":\"%064d\",\"trial\":%s}\n", id, 0, strcmp(ticket, "trial") ? "false" : "true");
		fclose(f);
	}
	/* A program that holds a watchdog, as the bootstrap's guard does. */
	if (*arg("guard=")) { int fd = open("/dev/watchdog0", O_WRONLY); check("a watchdog starts", fd >= 0 && write(fd, "", 1) == 1); }
	setenv("FES_FLASH_SETUP_TICKET", "/run/boot.json", 1);
	setenv("PATH", "/usr/bin", 1); setenv("FES_FLASH_SETUP", program, 1); setenv("FES_FLASH_SETUP_DATA", "/share", 1);
	pid_t pid = fork();
	if (!pid) {
		execl("/bin/sh", "sh", "/S39", "start", NULL);
		_exit(99);
	}
	/* The script ends when the normal software may start. Else wait for the
	 * result of the change. */
	int limit = atoi(arg("wait=")), page_was_open = 0;
	for (i = 0; i < (limit ? limit : 300) * 10; i++) {
		struct stat s;
		page_was_open |= page_open();
		if (waitpid(pid, &status, WNOHANG) == pid) {
			printf("NORMAL START, driver %s, exit %d\n", stat("/sys/module/fes_flash_setup", &s) ? "gone" : "there", WEXITSTATUS(status));
			printf("PAGE AT NORMAL START: %s, before: %s\n", page_open() ? "open" : "closed", page_was_open ? "open" : "closed");
			pid = 0;
			break;
		}
		if (!*arg("to_the_end=") && !stat("/card/FLASH-SETUP.TXT", &s)) {
			int fd = open("/card/FLASH-SETUP.TXT", O_RDONLY), n = read(fd, buf, sizeof(buf) - 1);
			close(fd); buf[n > 0 ? n : 0] = 0;
			char *r = strstr(buf, "Last result: ");
			if (r && strncmp(r + 13, "started", 7) && strncmp(r + 13, "please", 6)) { printf("RESULT %s", r + 13); break; }
		}
		usleep(100000);
	}
	sleep(2);
	printf("PAGE AT THE END: %s\n", page_open() ? "open" : "closed");
	show("LIGHT", "/light/brightness");
	show("LOG", "/run/fes-flash-setup.log");
	printf("RULES BROKEN %d\n", get("bad"));
	kill(-1, 9);
	while (wait(&status) > 0) ;
	sync();
	umount("/card");
}

int main(void)
{
	mount("p", "/proc", "proc", 0, 0); mount("s", "/sys", "sysfs", 0, 0); mount("dev", "/dev", "devtmpfs", 0, 0);
	int fd = open("/dev/console", O_RDWR);
	dup2(fd, 0); dup2(fd, 1); dup2(fd, 2); setvbuf(stdout, 0, _IONBF, 0);
	fd = open("/proc/cmdline", O_RDONLY); read(fd, line, sizeof(line) - 1); close(fd);
	char at[64]; snprintf(at, 64, "flash_at=%s", arg("flash_at="));
	check("stub loads", load("/stub.ko", at) == 0);
	if (!strcmp(arg("part="), "driver")) driver(); else setup();
	fd = open("/dev/kmsg", O_RDONLY | O_NONBLOCK);
	static char k[8193]; int n, faults = 0;
	while ((n = read(fd, k, 8192)) > 0 || errno == EPIPE) {
		if (n <= 0) { errno = 0; continue; }
		k[n] = 0;
		if (strstr(k, "Oops") || strstr(k, "WARNING:") || strstr(k, "BUG:") || strstr(k, "Unable to handle") || strstr(k, "Call trace")) faults++, printf("KERNEL %s", k);
	}
	check("no kernel faults", !faults);
	printf("TESTS END: %d run, %d failed\n", total, fails);
	sync();
	reboot(RB_POWER_OFF);
	for (;;) pause();
}
