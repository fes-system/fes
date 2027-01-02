// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "de25_menu_operations.hpp"
#include "de25_pr_endpoint.hpp"
#include "native/artifacts.hpp"
#include "native/core_package.hpp"
#include "native/de25_core_contract.hpp"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/de25_hdmi_pr_shell_session.hpp"
#include "native/de25_hps_window.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/de10_nano.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/generated/fes_de25_hps_window.hpp"
#include "native/generated/fes_de25_pr_control.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/linux/de25_fpga_manager.hpp"
#include "native/linux/de25_menu.hpp"
#include "native/linux/de25_pr_bridge_mmio.hpp"
#include "native/linux/menu_window.hpp"
#include "native/linux/mmio.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <array>
#include <cassert>
#include <cerrno>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <fstream>
#include <iostream>
#include <iterator>
#include <map>
#include <string>
#include <sys/file.h>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

namespace {

constexpr const char* kPof0Region = "0x01000000";
constexpr const char* kPof0Hash = "2c0d6265ab235995cbb9707bf9eb4dcae012babe77e817919a5c71a7489d9096";
constexpr const char* kRootQdbSha = "8ba0352cf923156331cb0fb452572fb4a50c9aec75ad82211aa4984d42c6536f";
constexpr const char* kIfSha = "72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209";
constexpr const char* kCrSha = "b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6";

std::string DomainSha(const char* domain, const std::string& payload)
{
	Sha256 h;
	h.Update(domain, std::strlen(domain));
	const char nul = '\0';
	h.Update(&nul, 1);
	h.Update(payload.data(), payload.size());
	return Sha256Hex(h.Final());
}

void Put(const std::string& p, const std::string& s)
{
	std::ofstream f(p, std::ios::binary | std::ios::trunc);
	f.write(s.data(), static_cast<std::streamsize>(s.size()));
	assert(f.good());
}

std::string Get(const std::string& p)
{
	std::ifstream f(p, std::ios::binary);
	return {(std::istreambuf_iterator<char>(f)), {}};
}

std::string ShaHex(const std::string& s)
{
	Sha256 h;
	h.Update(s.data(), s.size());
	return Sha256Hex(h.Final());
}

struct Time final : Clock {
	mutable std::uint64_t now = 0;
	std::uint64_t NowMs() const override { return now; }
	// These tests do real file I/O and fsync, so a busy host must not use up
	// the product's stall bounds. Each read advances: polling still ends.
	mutable std::uint64_t monotonic_ns = 0;
	std::uint64_t MonotonicNs() const override { return monotonic_ns += 1000u; }
};

struct BundlePersonaSpec {
	BundlePersonaSpec() = default;
	BundlePersonaSpec(std::string id_, std::string core_id_, std::string file_,
		std::uint32_t hardware_id_, std::string bytes_, std::string capture_ = {})
		: id(std::move(id_)), core_id(std::move(core_id_)), file(std::move(file_)),
		  hardware_id(hardware_id_), bytes(std::move(bytes_)), capture(std::move(capture_)) {}
	std::string id;
	std::string core_id;
	std::string file;
	std::uint32_t hardware_id = 0;
	std::string bytes;
	std::string capture;
	bool emit_capture = false;
	bool capture_non_string = false;
};

struct BundleDir {
	std::string root;
	std::string dir;
	std::vector<BundlePersonaSpec> specs;
	std::string shell_bytes = "rect83-hdmi-pr-shell-v1-payload";
	bool include_idle = true;
	bool zero_sta_rows = false;
	bool missing_slack = false;
	bool bad_sta = false;
	bool bad_slack = false;
	bool bad_pof0 = false;
	bool bad_record_digest = false;
	bool bad_build_id = false;
	bool bad_control_build_id = false;
	bool bad_package_id = false;
	bool large_record = false;
	int manifest_format = 2;
	bool old_control_derivation = false;
	bool omit_static_shell = false;
	bool bad_static_input = false;
	bool bad_static_tools = false;
	bool persona_in_static_params = false;
	mutable std::string last_build_id;
	mutable std::string last_control_build_id;

	BundleDir()
	{
		const char* tmp = std::getenv("TMPDIR");
		std::string pattern = (tmp && *tmp ? tmp : "/tmp");
		pattern += "/fes-pr-bundle-XXXXXX";
		std::vector<char> buf(pattern.begin(), pattern.end());
		buf.push_back('\0');
		char* made = mkdtemp(buf.data());
		assert(made);
		root = made;
		dir = root + "/bundle";
		assert(!mkdir(dir.c_str(), 0755));
		specs = {
			{"idle", "fes.menu", "persona_idle.rbf", 0xc0030001u, "idle-persona-bytes"},
			{"zx81", "fes.zx81", "persona_zx81.rbf", 0xc0030002u, "zx81-persona-bytes"},
			{"486sx", "fes.pc386", "persona_486sx.rbf", 0xc0030003u, "486sx-persona-bytes"},
		};
	}

	~BundleDir()
	{
		std::string cmd = "chmod -R u+rwX -- '" + root + "' && rm -rf -- '" + root + "'";
		assert(!std::system(cmd.c_str()));
	}

	void Materialize() const
	{
		const std::string shell_sha = ShaHex(shell_bytes);
		Put(dir + "/shell.core.rbf", shell_bytes);
		assert(!chmod((dir + "/shell.core.rbf").c_str(), 0444));

		std::string personas_csv;
		for (const auto& s : specs) {
			if (!include_idle && s.id == "idle") continue;
			if (!personas_csv.empty()) personas_csv += ",";
			personas_csv += s.id;
		}
		if (personas_csv.empty()) personas_csv = "zx81";

		std::string design_src =
			"\"boards/de25nano/producers/build_hdmi_pr_shell_package.py\":\"" + std::string(64, 'a') + "\"";
		if (large_record) {
			for (int i = 0; i < 800; ++i) {
				char buf[64];
				std::snprintf(buf, sizeof(buf), "cores/fes-common/pad_%04d.v", i);
				design_src += ",\"" + std::string(buf) + "\":\"" + std::string(64, 'b') + "\"";
			}
		}
		const std::string record_src =
			design_src.substr(0, design_src.find(',') == std::string::npos ? design_src.size() : design_src.find(',')) +
			",\"boards/de25nano/quartus.lock\":\"" + std::string(64, 'c') + "\"" +
			(design_src.find(',') == std::string::npos ? "" : design_src.substr(design_src.find(',')));

		// Canonical JSON objects: std::map keeps keys in sorted byte order.
		auto object = [](const std::map<std::string, std::string>& fields) {
			std::string out = "{";
			for (const auto& field : fields) {
				if (out.size() > 1) out += ",";
				out += "\"" + field.first + "\":" + field.second;
			}
			return out + "}";
		};
		auto quoted = [](const std::string& value) { return "\"" + value + "\""; };
		const std::map<std::string, std::string> static_fields = {
			{"clock_reset_sha256", quoted(kCrSha)},
			{"contract", quoted("de25-hdmi-pr-shell-v1")},
			{"device", quoted("A5EB013BB23BE4SCS")},
			{"hps_initialization", quoted("HPS FIRST")},
			{"interface_sha256", quoted(kIfSha)},
			{"pixel_clock_hz", "74250000"},
			{"placement", quoted("X2 Y5 X100 Y49")},
			{"programming_profile", quoted("de25-linux-computer-v1")},
			{"routing", quoted("X1 Y4 X101 Y50")},
			{"source_closure_policy", quoted("tracked-source-v1")},
			{"system_clock_hz", "100000000"},
		};
		auto design_fields = static_fields;
		design_fields["identity_policy"] = quoted("design-v1");
		design_fields["personas"] = quoted(personas_csv);
		auto record_fields = design_fields;
		record_fields["execution_sha256"] = quoted(std::string(64, 'd'));
		record_fields["toolchain_pins"] = quoted("{}");
		const std::string design_params = object(design_fields);
		const std::string record_params = object(record_fields);

		const std::string design_canon =
			"{"
			"\"abi_definition\":\"cores/fes-common/generated/fes_computer.vh\","
			"\"abi_definition_sha256\":\"" + std::string(64, '1') + "\","
			"\"dependencies\":{},"
			"\"format\":2,"
			"\"parameters\":" + design_params + ","
			"\"recipe\":\"boards/de25nano/producers/build_hdmi_pr_shell_package.py\","
			"\"recipe_sha256\":\"" + std::string(64, '2') + "\","
			"\"source_inputs\":{" + design_src + "}"
			"}";
		const std::string design_digest = DomainSha("fes-design-v1", design_canon);
		std::string orig_record =
			"{"
			"\"abi_definition\":\"cores/fes-common/generated/fes_computer.vh\","
			"\"abi_definition_sha256\":\"" + std::string(64, '1') + "\","
			"\"dependencies\":{},"
			"\"format\":2,"
			"\"parameters\":" + record_params + ","
			"\"recipe\":\"boards/de25nano/producers/build_hdmi_pr_shell_package.py\","
			"\"recipe_sha256\":\"" + std::string(64, '2') + "\","
			"\"repository\":\"https://github.com/fes-system/fes\","
			"\"revision\":\"" + std::string(40, '3') + "\","
			"\"source_inputs\":{" + record_src + "},"
			"\"tools\":{\"quartus\":\"26.3\"}"
			"}";
		std::string rec_digest = ShaHex(orig_record + "\n");
		if (bad_record_digest) rec_digest[0] = (rec_digest[0] == '0' ? '1' : '0');
		const std::string identities_json =
			"{\"design\":\"" + design_digest + "\",\"record\":\"" + rec_digest + "\"}";
		const std::string build_inputs =
			"{"
			"\"abi_definition\":\"cores/fes-common/generated/fes_computer.vh\","
			"\"abi_definition_sha256\":\"" + std::string(64, '1') + "\","
			"\"dependencies\":{},"
			"\"format\":2,"
			"\"identities\":" + identities_json + ","
			"\"parameters\":" + record_params + ","
			"\"recipe\":\"boards/de25nano/producers/build_hdmi_pr_shell_package.py\","
			"\"recipe_sha256\":\"" + std::string(64, '2') + "\","
			"\"repository\":\"https://github.com/fes-system/fes\","
			"\"revision\":\"" + std::string(40, '3') + "\","
			"\"source_inputs\":{" + record_src + "},"
			"\"tools\":{\"quartus\":\"26.3\"}"
			"}\n";
		Put(dir + "/build-inputs.json", build_inputs);
		assert(!chmod((dir + "/build-inputs.json").c_str(), 0444));

		std::string build_id = design_digest.substr(0, 32);
		if (bad_build_id) build_id[0] = (build_id[0] == '0' ? '1' : '0');
		auto static_params = static_fields;
		if (persona_in_static_params) static_params["personas"] = quoted(personas_csv);
		const std::string static_shell =
			"{"
			"\"format\":1,"
			"\"kind\":\"de25-hdmi-pr-static-shell\","
			"\"parameters\":" + object(static_params) + ","
			"\"source_inputs\":{"
				"\"boards/de25nano/producers/build_hdmi_pr_shell_package.py\":\"" + std::string(64, 'a') + "\","
				"\"boards/de25nano/quartus.lock\":\"" + std::string(64, bad_static_input ? 'e' : 'c') + "\""
			"},"
			"\"tools\":{\"quartus\":\"" + std::string(bad_static_tools ? "26.4" : "26.3") + "\"}"
			"}";
		std::string ctrl_id = old_control_derivation
			? DomainSha("fes-de25-hdmi-pr-control-v1", build_id).substr(0, 32)
			: DomainSha("fes-de25-hdmi-pr-static-control-v1", static_shell).substr(0, 32);
		if (bad_control_build_id) ctrl_id[0] = (ctrl_id[0] == '0' ? '1' : '0');
		last_build_id = build_id;
		last_control_build_id = ctrl_id;

		std::string personas_json = "[";
		std::string revs_json =
			"\"pr_base_b2\":{\"pof0\":{\"hash\":\"" + std::string(kPof0Hash) +
			"\",\"region_id\":\"" + std::string(kPof0Region) +
			"\"},\"sta_negative_rows\":0,\"sta_rows\":" + std::string(zero_sta_rows ? "0" : "19") +
			",\"sta_worst_slack\":0.026,\"status\":\"pass\"}";
		bool first = true;
		for (const auto& s : specs) {
			if (!include_idle && s.id == "idle") continue;
			Put(dir + "/" + s.file, s.bytes);
			assert(!chmod((dir + "/" + s.file).c_str(), 0444));
			const std::string psha = ShaHex(s.bytes);
			if (!first) personas_json += ",";
			first = false;
			personas_json += "{";
			if (s.capture_non_string) {
				personas_json += "\"capture\":123,";
			} else if (s.emit_capture || !s.capture.empty()) {
				personas_json += "\"capture\":\"" + s.capture + "\",";
			}
			personas_json +=
				"\"core_id\":\"" + s.core_id + "\","
				"\"file\":\"" + s.file + "\","
				"\"hardware_id\":" + std::to_string(s.hardware_id) + ","
				"\"id\":\"" + s.id + "\","
				"\"selection\":{"
					"\"base_sha256\":\"" + shell_sha + "\","
					"\"clock_reset_sha256\":\"" + std::string(kCrSha) + "\","
					"\"control_build_id\":\"" + ctrl_id + "\","
					"\"hardware_id\":" + std::to_string(s.hardware_id) + ","
					"\"interface_sha256\":\"" + std::string(kIfSha) + "\","
					"\"persona_sha256\":\"" + psha + "\","
					"\"pof0_hash\":\"" + std::string(kPof0Hash) + "\","
					"\"root_qdb_sha256\":\"" + std::string(kRootQdbSha) + "\""
				"},"
				"\"sha256\":\"" + psha + "\","
				"\"size\":" + std::to_string(s.bytes.size()) + "}";
			revs_json +=
				",\"persona_" + s.id + "_b2\":{"
				"\"integrity\":\"OK\","
				"\"pof0\":{\"hash\":\"" + std::string(bad_pof0 && s.id == "zx81" ? std::string(64, '0') : std::string(kPof0Hash)) +
				"\",\"region_id\":\"" + std::string(kPof0Region) + "\"},"
				"\"root_partition_reused\":true,"
				"\"sta_negative_rows\":" + std::string(bad_sta && s.id == "486sx" ? "1" : "0") + ","
				"\"sta_rows\":19,";
			if (!(missing_slack && s.id == "486sx")) {
				revs_json += "\"sta_worst_slack\":" + std::string(bad_slack && s.id == "486sx" ? "-0.001" : (s.id == "486sx" ? "0.002" : "0.026")) + ",";
			}
			revs_json += "\"status\":\"pass\"}";
		}
		personas_json += "]";

		const std::string manifest_head =
			"{"
			"\"build_id\":\"" + build_id + "\","
			"\"clock_reset_sha256\":\"" + std::string(kCrSha) + "\","
			"\"contract\":\"de25-hdmi-pr-shell-v1\","
			"\"control_build_id\":\"" + ctrl_id + "\","
			"\"csr_offsets\":{\"fes_pr_bridge_computer\":\"0x10300\",\"fes_pr_bridge_win_ctrl\":\"0x10400\",\"fes_pr_control\":\"0x10700\"},"
			"\"device\":\"A5EB013BB23BE4SCS\","
			"\"format\":" + std::to_string(manifest_format) + ","
			"\"interface_sha256\":\"" + std::string(kIfSha) + "\","
			"\"kind\":\"de25-hdmi-pr-shell-bundle\",";
		const std::string manifest_tail =
			"\"personas\":" + personas_json + ","
			"\"pof0\":{\"hash\":\"" + std::string(kPof0Hash) + "\",\"region_id\":\"" + std::string(kPof0Region) + "\"},"
			"\"programming_profile\":\"de25-linux-computer-v1\","
			"\"root_qdb_sha256\":\"" + std::string(kRootQdbSha) + "\","
			"\"shell\":{\"file\":\"shell.core.rbf\",\"sha256\":\"" + shell_sha + "\",\"size\":" + std::to_string(shell_bytes.size()) + "}" +
			(omit_static_shell ? std::string() : ",\"static_shell\":" + static_shell) +
			"}";
		std::string pkg_id = DomainSha("fes-hdmi-pr-shell-bundle-v1", manifest_head + manifest_tail);
		if (bad_package_id) pkg_id[0] = (pkg_id[0] == '0' ? '1' : '0');
		const std::string manifest = manifest_head + "\"package_id\":\"" + pkg_id + "\"," + manifest_tail + "\n";
		Put(dir + "/manifest.json", manifest);
		assert(!chmod((dir + "/manifest.json").c_str(), 0444));

		const std::string signoff =
			"{"
			"\"contract\":\"de25-hdmi-pr-shell-v1\","
			"\"format\":1,"
			"\"package_timing_admission\":true,"
			"\"pof0\":{\"hash\":\"" + std::string(kPof0Hash) + "\",\"region_id\":\"" + std::string(kPof0Region) + "\"},"
			"\"revisions\":{" + revs_json + "}"
			"}\n";
		Put(dir + "/timing-signoff.json", signoff);
		assert(!chmod((dir + "/timing-signoff.json").c_str(), 0444));
	}
};

void BundleValidationTests()
{
	{
		BundleDir b;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
		assert(bundle != nullptr);
		assert(bundle->build_id == b.last_build_id);
		assert(bundle->control_build_id == b.last_control_build_id);
		assert(bundle->Recheck().ok());
		const auto* p_id = bundle->FindPersona("zx81");
		const auto* p_core = bundle->FindPersona("fes.zx81");
		assert(p_id != nullptr && p_id == p_core && p_id->hardware_id == 0xc0030002u);
		std::array<std::uint32_t, 4> words{};
		assert(bundle->ControlBuildWords(&words).ok());
		const auto sel = bundle->SelectionFor(*p_id);
		assert(sel.base_sha256 == bundle->shell_sha256 && sel.persona_sha256 == p_id->sha256);
		assert(sel.control_build_id == b.last_control_build_id && sel.persona_id == 0xc0030002u);
	}
	{
		BundleDir b;
		b.Materialize();
		assert(!chmod((b.dir + "/persona_zx81.rbf").c_str(), 0644));
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		const Error err = OpenDe25HdmiPrShellBundle(b.dir, &bundle);
		assert(!err.ok() && !bundle);
	}
	{
		BundleDir b;
		b.Materialize();
		Put(b.dir + "/rogue.bin", "unexpected");
		assert(!chmod((b.dir + "/rogue.bin").c_str(), 0444));
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.Materialize();
		assert(!symlink("/etc/passwd", (b.dir + "/link").c_str()));
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.include_idle = false;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.zero_sta_rows = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.missing_slack = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_sta = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_slack = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_record_digest = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_build_id = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_control_build_id = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_package_id = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.large_record = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.bad_pof0 = true;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(!OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	}
	{
		BundleDir b;
		b.specs.push_back({"pong", "fes.pong", "persona_pong.rbf", 0xc0030004u, "pong-persona-bytes"});
		b.specs.push_back({"riscv", "fes.riscv", "persona_riscv.rbf", 0xc0030005u, "riscv-persona-bytes"});
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
		assert(bundle->personas.size() == 5);
		const auto* pong = bundle->FindPersona("pong");
		assert(pong && pong->hardware_id == 0xc0030004u && bundle->FindPersona("fes.pong") == pong);
		const auto* riscv = bundle->FindPersona("riscv");
		assert(riscv && riscv->hardware_id == 0xc0030005u && bundle->FindPersona("fes.riscv") == riscv);
	}
	{
		BundleDir b;
		b.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> bundle;
		assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
		assert(!chmod((b.dir + "/persona_zx81.rbf").c_str(), 0644));
		Put(b.dir + "/persona_zx81.rbf", "tampered-zx81-bytes");
		assert(!chmod((b.dir + "/persona_zx81.rbf").c_str(), 0444));
		assert(!bundle->Recheck().ok());
	}
	{
		// Trusted-root confinement, expected_package_id binding, resolution, and signature.json.
		BundleDir trusted_b;
		trusted_b.Materialize();
		BundleDir outside_b;
		outside_b.Materialize();

		std::unique_ptr<De25HdmiPrShellBundle> raw;
		assert(OpenDe25HdmiPrShellBundle(trusted_b.dir, &raw).ok());
		const std::string pkg_id = raw->package_id;
		const std::string bi_sha = ShaHex(Get(trusted_b.dir + "/build-inputs.json"));
		const std::string ts_sha = ShaHex(Get(trusted_b.dir + "/timing-signoff.json"));

		const std::string trusted_root = trusted_b.root + "/shells";
		assert(mkdir(trusted_root.c_str(), 0755) == 0);
		const std::string installed = trusted_root + "/" + pkg_id;
		assert(mkdir(installed.c_str(), 0755) == 0);
		for (const char* name : {"build-inputs.json", "manifest.json", "timing-signoff.json",
				"shell.core.rbf", "persona_idle.rbf", "persona_zx81.rbf", "persona_486sx.rbf"}) {
			const std::string dst = installed + "/" + name;
			Put(dst, Get(trusted_b.dir + "/" + name));
			assert(!chmod(dst.c_str(), 0444));
		}

		const std::vector<std::string> roots = {trusted_root};
		std::string resolved;
		assert(ResolveDe25HdmiPrShellBundlePath(roots, pkg_id, &resolved).ok());
		assert(resolved == installed);
		assert(ResolveDe25HdmiPrShellBundlePath(roots, std::string(64, '0'), &resolved).code == ErrorCode::invalid_package);

		std::unique_ptr<De25HdmiPrShellBundle> confined;
		assert(OpenDe25HdmiPrShellBundle(roots, installed, pkg_id, &confined).ok());
		assert(!confined->signed_bundle && confined->signature_key_id.empty());

		// Outside trusted root, dotdot escape, symlink, or package_id mismatch must fail closed.
		assert(OpenDe25HdmiPrShellBundle(roots, outside_b.dir, pkg_id, &confined).code == ErrorCode::invalid_package);
		assert(OpenDe25HdmiPrShellBundle(roots, trusted_root + "/../bundle", "", &confined).code == ErrorCode::invalid_package);
		const std::string sym_bundle = trusted_root + "/symlinked";
		assert(symlink(outside_b.dir.c_str(), sym_bundle.c_str()) == 0);
		assert(OpenDe25HdmiPrShellBundle(roots, sym_bundle, "", &confined).code == ErrorCode::invalid_package);
		assert(OpenDe25HdmiPrShellBundle(roots, installed, std::string(64, 'f'), &confined).code == ErrorCode::invalid_package);

		// Valid signature.json metadata sets signed_bundle and signature_key_id.
		const std::string b64_64(86, 'A');
		const std::string sig_ok =
			"{"
			"\"algorithm\":\"ed25519\","
			"\"build_inputs_sha256\":\"" + bi_sha + "\","
			"\"format\":1,"
			"\"key_id\":\"0123456789abcdef\","
			"\"package_id\":\"" + pkg_id + "\","
			"\"signature\":\"" + b64_64 + "==\","
			"\"timing_signoff_sha256\":\"" + ts_sha + "\""
			"}\n";
		Put(installed + "/signature.json", sig_ok);
		assert(!chmod((installed + "/signature.json").c_str(), 0444));
		assert(OpenDe25HdmiPrShellBundle(roots, installed, pkg_id, &confined).ok());
		assert(confined->signed_bundle && confined->signature_key_id == "0123456789abcdef");

		// Mismatched signature digest must fail closed.
		assert(!chmod((installed + "/signature.json").c_str(), 0644));
		Put(installed + "/signature.json",
			"{"
			"\"algorithm\":\"ed25519\","
			"\"build_inputs_sha256\":\"" + std::string(64, '0') + "\","
			"\"format\":1,"
			"\"key_id\":\"0123456789abcdef\","
			"\"package_id\":\"" + pkg_id + "\","
			"\"signature\":\"" + b64_64 + "==\","
			"\"timing_signoff_sha256\":\"" + ts_sha + "\""
			"}\n");
		assert(!chmod((installed + "/signature.json").c_str(), 0444));
		assert(!OpenDe25HdmiPrShellBundle(roots, installed, pkg_id, &confined).ok());
	}
	{
		// Schema v2 derives control_build_id from the static shell identity;
		// the old build_id derivation and schema v1 are refused by name.
		auto refused = [](BundleDir& b, const std::string& want) {
			b.Materialize();
			std::unique_ptr<De25HdmiPrShellBundle> bundle;
			const Error err = OpenDe25HdmiPrShellBundle(b.dir, &bundle);
			if (err.ok() || bundle || err.message.find(want) == std::string::npos) {
				std::cerr << "expected refusal containing '" << want << "', got '" << err.message << "'\n";
				assert(false);
			}
		};
		{
			BundleDir b;
			b.old_control_derivation = true;
			refused(b, "control_build_id differs from its static shell identity");
		}
		{
			BundleDir b;
			b.manifest_format = 1;
			refused(b, "format 1 is no longer accepted");
		}
		{
			BundleDir b;
			b.manifest_format = 1;
			b.old_control_derivation = true;
			b.omit_static_shell = true;
			refused(b, "format 1 is no longer accepted");
		}
		{
			BundleDir b;
			b.manifest_format = 3;
			refused(b, "header/contract differs");
		}
		{
			BundleDir b;
			b.omit_static_shell = true;
			refused(b, "static_shell keys differ");
		}
		{
			BundleDir b;
			b.bad_static_input = true;
			refused(b, "static_shell source input boards/de25nano/quartus.lock differs");
		}
		{
			BundleDir b;
			b.bad_static_tools = true;
			refused(b, "static_shell tools differ");
		}
		{
			BundleDir b;
			b.persona_in_static_params = true;
			refused(b, "static_shell parameter set differs");
		}
		{
			for (const std::string& cap : {std::string(), std::string("de25-native"), std::string("pc386-native")}) {
				BundleDir b;
				b.specs[1].emit_capture = true;
				b.specs[1].capture = cap;
				b.Materialize();
				std::unique_ptr<De25HdmiPrShellBundle> bundle;
				assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
				assert(bundle->FindPersona("zx81")->capture == cap);
			}
		}
		{
			BundleDir b;
			b.specs[0].emit_capture = true;
			b.specs[0].capture = "";
			b.Materialize();
			std::unique_ptr<De25HdmiPrShellBundle> bundle;
			assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
			assert(bundle->FindPersona("idle")->capture.empty());
		}
		{
			BundleDir b;
			b.specs[1].capture_non_string = true;
			refused(b, "capture field must be a string");
		}
		{
			BundleDir b;
			b.specs[1].capture = "vga-raw";
			refused(b, "unsupported persona capture value");
		}
		{
			BundleDir b;
			b.specs[0].capture = "de25-native";
			refused(b, "idle persona cannot declare capture");
		}
		{
			BundleDir b;
			b.specs[0].capture = "pc386-native";
			refused(b, "idle persona cannot declare capture");
		}
	}
	std::cout << "bundle validation & tamper detection pass\n";
}

struct MockBridgePhysMmio final : Mmio {
	std::uint32_t gpo = 0x80000000u; // Stale request toggle from previous persona.
	std::uint32_t status = 0x7u;     // bit0=!pr_frozen_q, bit1=grant_valid, bit2=window_idle
	bool ack = false;                // Fresh incoming persona resets GPI ACK to 0!
	std::uint16_t abi_tag = FesComputerAbiTag;
	std::uint32_t capabilities = 0x0015u;
	bool running = false;
	std::vector<std::uint32_t> read_addrs, write_addrs;
	std::function<void()> on_read;

	Error Read32(std::uint32_t addr, std::uint32_t* val) override
	{
		read_addrs.push_back(addr);
		if (on_read) on_read();
		if (addr < De25ComputerCpuBase || addr > De25ComputerCpuBase + 0x1cu)
			return {ErrorCode::io_failed, "unexpected address", "test"};
		const std::uint32_t off = addr - De25ComputerCpuBase;
		if (off == 0x00u) {
			*val = gpo;
			return {};
		}
		if (off == 0x08u) {
			*val = status;
			return {};
		}
		if (off >= 0x10u) {
			*val = 0xdeadbeefu;
			return {};
		}
		// Compute GP GPI response from latched gpo.
		const std::uint8_t opcode = static_cast<std::uint8_t>((gpo & FesSimpleComputerOpcodeMask) >> 24);
		const std::uint8_t index = static_cast<std::uint8_t>((gpo & FesSimpleComputerIndexMask) >> 16);
		const std::uint16_t arg = static_cast<std::uint16_t>(gpo & FesSimpleComputerArgumentMask);
		std::uint16_t rsp = 0;
		bool err = false;
		if (opcode == FesSimpleComputerOpcodeIdentity) {
			if (index == FesSimpleComputerIdentityMagic0Index) rsp = static_cast<std::uint16_t>(FesSimpleComputerIdentityMagic0);
			else if (index == FesSimpleComputerIdentityMagic1Index) rsp = static_cast<std::uint16_t>(FesSimpleComputerIdentityMagic1);
			else if (index == FesSimpleComputerIdentityAbiTagIndex) rsp = abi_tag;
			else if (index == FesSimpleComputerIdentityCapabilitiesIndex) rsp = static_cast<std::uint16_t>(capabilities);
			else err = true;
		} else if (opcode == FesSimpleComputerOpcodeExecution && index == FesSimpleComputerControlIndex) {
			if (arg == FesSimpleComputerExecutionHoldReset) running = false;
			else if (arg == FesSimpleComputerExecutionRelease) running = true;
			else err = true;
		} else {
			err = true;
			rsp = FesSimpleComputerErrorInvalidOpcode;
		}
		*val = FesSimpleComputerSignature |
			(ack ? FesSimpleComputerAckMask : 0u) |
			(err ? FesSimpleComputerErrorMask : 0u) | rsp;
		return {};
	}

	Error Write32(std::uint32_t addr, std::uint32_t val) override
	{
		write_addrs.push_back(addr);
		if (addr != De25ComputerCpuBase)
			return {ErrorCode::io_failed, "unexpected write address", "test"};
		const bool req = (val & FesSimpleComputerRequestMask) != 0;
		gpo = val;
		ack = req;
		return {};
	}
};

void BridgeMmioAndGpTests()
{
	MockBridgePhysMmio phys;
	De25PrBridgeMmio bridge(phys);
	std::uint32_t dummy = 0;
	// Allowlist enforcement.
	assert(!bridge.Read32(0x01u, &dummy).ok());
	assert(!bridge.Read32(0x20u, &dummy).ok());
	assert(!bridge.Write32(0x04u, 0u).ok());
	assert(!bridge.Write32(0x08u, 0u).ok());
	assert(!bridge.Write32(0x08u, 2u).ok());
	assert(phys.read_addrs.empty() && phys.write_addrs.empty());
	assert(bridge.Read32(0x10u, &dummy).ok() && dummy == 0xdeadbeefu);

	// Stale GPO (req=1) vs freshly reset persona (ack=0) succeeds via FesGpTransport::de25_pr_bridge.
	Time clk;
	FesGp gp(bridge, clk, FesGpTransport::de25_pr_bridge);
	std::uint16_t rsp = 0;
	assert(gp.Exchange(FesSimpleComputerOpcodeIdentity,
		FesSimpleComputerIdentityMagic0Index, 0, clk.NowMs() + 50, &rsp).ok());
	assert(rsp == FesSimpleComputerIdentityMagic0);

	// Frozen PR slot status (bit 0 == 0) refuses exchange cleanly.
	phys.status = 0x6u;
	assert(!gp.Exchange(FesSimpleComputerOpcodeIdentity,
		FesSimpleComputerIdentityMagic1Index, 0, clk.NowMs() + 50, &rsp).ok());
	assert(gp.Poisoned());

	// One exchange stays bounded to 100 ms even when NowMs() is stalled.
	phys.status = 0x7u;
	FesGp stalled(bridge, clk, FesGpTransport::de25_pr_bridge);
	phys.on_read = [&] { clk.monotonic_ns += 100u * 1000000u; };
	const Error late = stalled.Exchange(FesSimpleComputerOpcodeIdentity,
		FesSimpleComputerIdentityMagic0Index, 0, clk.NowMs() + 500, &rsp);
	assert(late.message == "FES GP DE25 PR bridge completion deadline exceeded");
	assert(stalled.Poisoned());
	std::cout << "De25PrBridgeMmio allowlist and FesGp(de25_pr_bridge) toggle pass\n";
}

// A run of image bytes: every word arrives once and in order, on a fraction of
// the register accesses of whole exchanges, and every failure ends the run.
void SendBytesTests(const FesGpTransport transport)
{
	// The atomic bridge has its registers elsewhere, a fault register and a busy bit.
	static bool atomic; atomic = transport == FesGpTransport::de25_computer;
	// The DE10 has no bridge, and takes a word's fields before its request.
	static bool de10; de10 = transport == FesGpTransport::de10_gp;
	static std::uint32_t command, answer;
	command = de10 ? kFpgaGpoAddress : atomic ? FesDe25ComputerGpoOffset : 0x00u;
	answer = de10 ? kSpiGpiAddress : atomic ? FesDe25ComputerGpiOffset : 0x04u;
	struct Mailbox final : Mmio {
		std::uint32_t gpo = 0, status = atomic ? FesDe25ComputerStatusReady : 0x7u, fault = 0, signature = FesSimpleComputerSignature;
		std::vector<std::pair<unsigned, unsigned>> words;
		std::size_t reject_at = 1000, freeze_at = 1000, silent_at = 1000, accesses = 0;
		unsigned delay = 0, wait = 0;
		std::uint32_t response = FesSimpleComputerSignature;
		Error Read32(std::uint32_t offset, std::uint32_t* value) override
		{
			++accesses;
			if (offset == command) *value = gpo;
			else if (!de10 && offset == 0x08u) *value = status |
				(atomic && ((gpo & FesSimpleComputerRequestMask) != 0) != ((response & FesSimpleComputerAckMask) != 0) ?
					FesDe25ComputerStatusBusy : 0u);
			else if (atomic && offset == FesDe25ComputerIdOffset) *value = FesDe25ComputerIdentity;
			else if (atomic && offset == FesDe25ComputerVersionOffset) *value = FesDe25ComputerVersion;
			else if (atomic && offset == FesDe25ComputerFaultOffset) *value = fault;
			else if (offset == answer) {
				if (wait != 0) --wait;
				else if (words.size() <= silent_at)
					response = signature | ((gpo & FesSimpleComputerRequestMask) ? FesSimpleComputerAckMask : 0u) |
						(words.size() > reject_at ? FesSimpleComputerErrorMask | FesSimpleComputerErrorInvalidState : 0u);
				*value = response;
			} else return {ErrorCode::io_failed, "unexpected read", "test"};
			return {};
		}
		Error Write32(std::uint32_t offset, std::uint32_t value) override
		{
			++accesses;
			assert(offset == command);
			if (de10 && ((value ^ gpo) & FesSimpleComputerRequestMask) == 0) {
				// The word before must have been acknowledged by now.
				assert(((response & FesSimpleComputerAckMask) != 0) == ((gpo & FesSimpleComputerRequestMask) != 0));
				gpo = value;
				return {};
			}
			assert(((value ^ gpo) & FesSimpleComputerRequestMask) != 0);
			if (de10) assert((value ^ gpo) == FesSimpleComputerRequestMask);
			gpo = value;
			wait = delay;
			words.push_back({(value & FesSimpleComputerIndexMask) >> 16, value & FesSimpleComputerArgumentMask});
			if (words.size() == freeze_at) {
				status = atomic ? FesDe25ComputerStatusFault : 0x6u;
				fault = FesDe25ComputerFaultReset;
			}
			return {};
		}
	};
	std::vector<std::uint8_t> bytes(512);
	for (std::size_t n = 0; n < bytes.size(); ++n) bytes[n] = static_cast<std::uint8_t>(n * 7 + n / 256);
	Time clk;
	for (const unsigned delay : {0u, 3u}) {
		for (const std::size_t length : {512u, 511u, 2u, 1u}) {
			Mailbox box;
			box.delay = delay;
			FesGp gp(box, clk, transport);
			assert(gp.SendBytes(5, bytes.data(), length, clk.NowMs() + 1000).ok());
			assert(!gp.Poisoned() && box.words.size() == (length + 1) / 2);
			for (std::size_t n = 0; n < box.words.size(); ++n) {
				const unsigned high = 2 * n + 1 < length ? bytes[2 * n + 1] : 0u;
				assert(box.words[n].first == n && box.words[n].second == (bytes[2 * n] | high << 8));
			}
			if (length == 512u) assert(box.accesses < (3 + de10 + delay) * 256u);
			// The mailbox takes an ordinary exchange straight after.
			std::uint16_t response = 1;
			assert(gp.Exchange(5, 0, 0, clk.NowMs() + 1000, &response).ok() && response == 0);
		}
	}
	{
		// A rejected word ends the run, and the mailbox stays usable.
		Mailbox box;
		box.reject_at = 10;
		FesGp gp(box, clk, transport);
		const Error error = gp.SendBytes(5, bytes.data(), 512, clk.NowMs() + 1000);
		assert(error.message == "FES GP command rejected with response " + std::to_string(FesSimpleComputerErrorInvalidState));
		assert(box.words.size() == 11 && !gp.Poisoned());
	}
	if (!de10) {
		// A slot that froze or a bridge that failed on the way fails the run.
		Mailbox box;
		box.freeze_at = 20;
		FesGp gp(box, clk, transport);
		assert(!gp.SendBytes(5, bytes.data(), 512, clk.NowMs() + 1000).ok() && gp.Poisoned());
	}
	{
		// A word without an answer ends at the limit for one exchange.
		Time late;
		Mailbox box;
		box.silent_at = 30;
		struct Slow final : Mmio {
			Mailbox& box; Time& time;
			Slow(Mailbox& b, Time& t) : box(b), time(t) {}
			Error Read32(std::uint32_t o, std::uint32_t* v) override { time.monotonic_ns += 1000000u; return box.Read32(o, v); }
			Error Write32(std::uint32_t o, std::uint32_t v) override { return box.Write32(o, v); }
		} slow(box, late);
		FesGp gp(slow, late, transport);
		assert(!gp.SendBytes(5, bytes.data(), 512, late.NowMs() + 10000).ok() && gp.Poisoned());
		assert(box.words.size() == 31);
	}
	{
		Mailbox box;
		FesGp gp(box, clk, transport);
		assert(!gp.SendBytes(5, bytes.data(), 0, clk.NowMs() + 1000).ok());
		assert(!gp.SendBytes(5, bytes.data(), 513, clk.NowMs() + 1000).ok() && box.accesses == 0);
	}
	std::cout << "FesGp::SendBytes tests pass\n";
}

void MenuAudioTests()
{
	struct AudioMmio final : Mmio {
		std::uint32_t csr = 0x4d411000u;
		bool fail_read = false;
		bool fail_write = false;
		int fail_write_at = -1;
		std::vector<std::uint32_t> reads;
		std::vector<std::pair<std::uint32_t, std::uint32_t>> writes;
		Error Read32(std::uint32_t offset, std::uint32_t* value) override
		{
			reads.push_back(offset);
			if (fail_read) return {ErrorCode::io_failed, "read boom", "transport"};
			if (offset == 0x0cu && value) {
				*value = csr;
				return {};
			}
			return {ErrorCode::io_failed, "unexpected read", "transport"};
		}
		Error Write32(std::uint32_t offset, std::uint32_t value) override
		{
			if (fail_write && (fail_write_at < 0 || static_cast<int>(writes.size()) >= fail_write_at))
				return {ErrorCode::io_failed, "write boom", "transport"};
			writes.push_back({offset, value});
			return {};
		}
	};

	Time clk;
	// Packing (including negative int16 values), magic probe, and clear bit.
	{
		AudioMmio mmio;
		FesGp gp(mmio, clk, FesGpTransport::de25_pr_bridge);
		const std::int16_t pcm[] = {-32768, 32767, -1, 0, 1234, -5678};
		assert(gp.PlayMenuAudio(pcm, 3).ok());
		assert(mmio.reads.size() == 1 && mmio.reads[0] == 0x0cu);
		assert(mmio.writes.size() == 4);
		assert(mmio.writes[0].first == 0x08u && mmio.writes[0].second == 0x01u);
		assert(mmio.writes[1].first == 0x0cu && mmio.writes[1].second == 0x80007fffu);
		assert(mmio.writes[2].first == 0x0cu && mmio.writes[2].second == 0xffff0000u);
		assert(mmio.writes[3].first == 0x0cu && mmio.writes[3].second == 0x04d2e9d2u);
		assert(!gp.Poisoned());
	}
	// Cap at 2048 frames.
	{
		AudioMmio mmio;
		FesGp gp(mmio, clk, FesGpTransport::de25_pr_bridge);
		std::vector<std::int16_t> big((2048u + 64u) * 2u, 42);
		assert(gp.PlayMenuAudio(big.data(), 2048u + 64u).ok());
		assert(mmio.writes.size() == 1u + 2048u);
	}
	// Old bitstream without 0x4d41 magic returns unsupported_interface and never poisons.
	{
		AudioMmio mmio;
		mmio.csr = 0x00001000u;
		FesGp gp(mmio, clk, FesGpTransport::de25_pr_bridge);
		const std::int16_t pcm[] = {1, 2};
		const Error err = gp.PlayMenuAudio(pcm, 1);
		assert(!err.ok() && err.code == ErrorCode::unsupported_interface);
		assert(mmio.writes.empty() && !gp.Poisoned());
	}
	// Read/write errors never poison FesGp.
	{
		AudioMmio mmio;
		mmio.fail_read = true;
		FesGp gp(mmio, clk, FesGpTransport::de25_pr_bridge);
		const std::int16_t pcm[] = {1, 2};
		assert(!gp.PlayMenuAudio(pcm, 1).ok() && !gp.Poisoned());
	}
	{
		AudioMmio mmio;
		mmio.fail_write = true;
		mmio.fail_write_at = 1;
		FesGp gp(mmio, clk, FesGpTransport::de25_pr_bridge);
		const std::int16_t pcm[] = {1, 2, 3, 4};
		assert(!gp.PlayMenuAudio(pcm, 2).ok() && !gp.Poisoned());
	}
	// Non-PR-bridge transport rejects cleanly without MMIO ops.
	{
		AudioMmio mmio;
		FesGp gp(mmio, clk, FesGpTransport::de10_gp);
		const std::int16_t pcm[] = {1, 2};
		const Error err = gp.PlayMenuAudio(pcm, 1);
		assert(!err.ok() && err.code == ErrorCode::unsupported_interface);
		assert(mmio.reads.empty() && mmio.writes.empty());
	}
	std::cout << "FesGp::PlayMenuAudio tests pass\n";
}

struct SessionOps final : De25FpgaTestOperations {
	De25FpgaTestPaths& paths;
	Time& time;
	mister_test::de25_pr::Endpoint& endpoint;
	LinuxMmioTestOperations* startup = nullptr;
	std::string expected_base, expected_persona, control_build_id;
	std::uint32_t loaded_hw_persona = 0;

	SessionOps(De25FpgaTestPaths& p, Time& t, mister_test::de25_pr::Endpoint& ep)
		: paths(p), time(t), endpoint(ep) {}

	LinuxMmioTestOperations* StartupRegisters() override { return startup; }
	std::string Dir(const char* name = "fes-runtime") const { return paths.config + "/device-tree/overlays/" + name; }
	std::string Name(int fd) const
	{
		struct stat opened{}, candidate{};
		assert(!fstat(fd, &opened));
		for (const char* name : {"fes-runtime", "fes-runtime-persona"}) {
			if (!stat((Dir(name) + "/dtbo").c_str(), &candidate) &&
				opened.st_dev == candidate.st_dev && opened.st_ino == candidate.st_ino) return name;
		}
		assert(false);
		return {};
	}
	int Create(int parent, const char* name) override
	{
		if (mkdirat(parent, name, 0700)) return -1;
		Put(Dir(name) + "/dtbo", "");
		Put(Dir(name) + "/status", "unapplied\n");
		return 0;
	}
	ssize_t Write(int fd, const unsigned char* p, std::size_t n) override
	{
		const auto name = Name(fd);
		const char* file = name == "fes-runtime" ? "fes-runtime-core.rbf" : "fes-runtime-persona.rbf";
		assert(Get(paths.firmware + "/" + file) == (name == "fes-runtime" ? expected_base : expected_persona));
		return write(fd, p, n);
	}
	int Close(int fd) override
	{
		const auto name = Name(fd);
		const int r = close(fd);
		assert(!r);
		Put(Dir(name.c_str()) + "/status", "applied\n");
		Put(paths.state, "operating\n");
		if (name == "fes-runtime") {
			endpoint = mister_test::de25_pr::Endpoint{};
			if (!control_build_id.empty()) {
				endpoint.registers[FesDe25PrControlBuildId0Offset] = static_cast<std::uint32_t>(std::stoul(control_build_id.substr(0, 8), nullptr, 16));
				endpoint.registers[FesDe25PrControlBuildId1Offset] = static_cast<std::uint32_t>(std::stoul(control_build_id.substr(8, 8), nullptr, 16));
				endpoint.registers[FesDe25PrControlBuildId2Offset] = static_cast<std::uint32_t>(std::stoul(control_build_id.substr(16, 8), nullptr, 16));
				endpoint.registers[FesDe25PrControlBuildId3Offset] = static_cast<std::uint32_t>(std::stoul(control_build_id.substr(24, 8), nullptr, 16));
			}
		} else {
			endpoint.loaded_persona = loaded_hw_persona;
		}
		return 0;
	}
	int Remove(int parent, const char* name) override
	{
		unlink((Dir(name) + "/dtbo").c_str());
		unlink((Dir(name) + "/status").c_str());
		return unlinkat(parent, name, AT_REMOVEDIR);
	}
	ssize_t WriteSearch(int fd, const char* p, std::size_t n) override
	{
		if (n == 1) {
			assert(p[0] == '\0');
			return write(fd, "\n", 1);
		}
		const auto count = write(fd, p, n);
		assert(write(fd, "\n", 1) == 1);
		return count;
	}
};

struct SessionMmioOps final : LinuxMmioTestOperations {
	mister_test::de25_pr::Endpoint& endpoint;
	explicit SessionMmioOps(mister_test::de25_pr::Endpoint& ep) : endpoint(ep) {}
	std::size_t PageSize() const override { return 4096; }
	int Open() override { return 7; }
	int Close(int fd) override { assert(fd == 7); return 0; }
	int Map(int fd, std::uint64_t page, std::size_t span, void** addr) override
	{
		assert(fd == 7 && page == 0x20010000u && span == 4096);
		*addr = this;
		return 0;
	}
	int Unmap(void* addr, std::size_t span) override
	{
		assert(addr == this && span == 4096);
		return 0;
	}
	int Read32(void* addr, std::size_t offset, std::uint32_t* val) override
	{
		assert(addr == this && offset >= 0x700 && offset <= 0x73c);
		return endpoint.Read32(offset - 0x700u, val).ok() ? 0 : -1;
	}
	int Write32(void* addr, std::size_t offset, std::uint32_t val) override
	{
		assert(addr == this && (offset == 0x70cu || offset == 0x710u));
		return endpoint.Write32(offset - 0x700u, val).ok() ? 0 : -1;
	}
};

struct StubScanout final : De25ShellScanout {
	int binds = 0, activates = 0, configures = 0, enables = 0, submits = 0, polls = 0, revokes = 0;
	bool fail_configure = false;
	bool needs_recovery = false;
	bool fail_recovery_revoke = false;
	bool fail_recovery_bind = false;
	std::function<void(const char*)> on_event;
	std::array<std::uint32_t, 4> expected_words{};
	std::uint32_t last_seq = 0;

	Error Bind(const std::array<std::uint32_t, 4>& words, std::uint64_t) override
	{
		if (on_event) on_event("scanout_bind");
		expected_words = words;
		++binds;
		if (fail_recovery_bind) return {ErrorCode::io_failed, "injected recovery bind error", "menu"};
		return {};
	}
	Error Activate(bool, bool) override { if (on_event) on_event("scanout_activate"); ++activates; return {}; }
	Error Configure(std::uint64_t) override
	{
		if (on_event) on_event("scanout_configure");
		++configures;
		if (fail_configure) return {ErrorCode::io_failed, "injected scanout configure error", "menu"};
		return {};
	}
	Error Enable(std::uint64_t) override { if (on_event) on_event("scanout_enable"); ++enables; needs_recovery = false; return {}; }
	Error Submit(std::uint8_t, std::uint32_t seq, std::uint64_t) override
	{
		++submits;
		last_seq = seq;
		return {};
	}
	Error PollScanout(std::uint64_t, MenuDisplayInfo* info) override
	{
		++polls;
		*info = {};
		info->configured = true;
		info->enabled = true;
		info->displayed_sequence = last_seq;
		return {};
	}
	Error Revoke() override
	{
		if (on_event) on_event("scanout_revoke");
		++revokes;
		if (fail_recovery_revoke) return {ErrorCode::io_failed, "injected recovery revoke error", "menu"};
		return {};
	}
	bool NeedsRecovery() const override { return needs_recovery; }
};

struct StubWindowOps final : De25WindowOperations {
	mister_test::de25_pr::Endpoint& endpoint;
	De25WindowGrant grant;
	bool fail_unless_frozen = true;
	int allocates = 0, releases = 0, revokes = 0;
	int next = 30;
	explicit StubWindowOps(mister_test::de25_pr::Endpoint& ep, const std::array<std::uint32_t, 4>& words)
		: endpoint(ep)
	{
		grant.generation = 9;
		grant.version = FesDe25HpsWindowVersion;
		grant.span = FesDe25HpsWindowSpan;
		grant.status = FesDe25HpsWindowStatusGranted | FesDe25HpsWindowStatusDrained | FesDe25HpsWindowStatusHeld;
		grant.build_id = words;
	}
	bool Available() override { return true; }
	Error Allocate(int* w) override
	{
		// Verify fes_pr_control is FROZEN before WIN_CMD_GRANT executes in Open()!
		if (fail_unless_frozen) {
			assert((endpoint.registers[FesDe25PrControlStatusOffset] & FesDe25PrControlStatusFrozen) != 0);
		}
		++allocates;
		*w = next++;
		return {};
	}
	Error Info(int, De25WindowGrant* out) override {
		*out = grant;
		// In hardware, Held reflects PR freeze, not the execution HoldReset.
		if (endpoint.registers[FesDe25PrControlStatusOffset] & FesDe25PrControlStatusFrozen)
			out->status |= FesDe25HpsWindowStatusHeld;
		else
			out->status &= ~FesDe25HpsWindowStatusHeld;
		return {};
	}
	Error DuplicateForCapture(int, int* fd) override { *fd = 99; return {}; }
	Error Grant(int, std::uint64_t offset, std::uint64_t bytes, int* r) override
	{
		const int handle = next++;
		regions[handle] = {offset, bytes};
		*r = handle;
		return {};
	}
	Error Map(int handle, std::size_t size, void** ptr) override
	{
		std::vector<unsigned char>& buf = mapped_buffers[handle];
		buf.assign(size, 0xa5); // Non-sentinel proves ZeroPc386GuestMemory cleared RAM/VRAM.
		ptrs[buf.data()] = handle;
		*ptr = buf.data();
		return {};
	}
	void Unmap(void* p, std::size_t) override
	{
		auto it = ptrs.find(p);
		if (it != ptrs.end()) {
			const int handle = it->second;
			const auto reg = regions.find(handle);
			if (reg != regions.end() && mapped_buffers.count(handle)) {
				const auto& buf = mapped_buffers[handle];
				bool all_zero = true;
				for (unsigned char b : buf) {
					if (b != 0) { all_zero = false; break; }
				}
				recorded_zero_regions.push_back({reg->second.first, reg->second.second, all_zero});
			}
			ptrs.erase(it);
		}
	}
	Error Revoke(int handle) override
	{
		++revokes;
		mapped_buffers.erase(handle);
		regions.erase(handle);
		return {};
	}
	struct RecordedRegion {
		std::uint64_t offset, bytes;
		bool all_zero;
	};
	std::map<int, std::pair<std::uint64_t, std::uint64_t>> regions;
	std::map<int, std::vector<unsigned char>> mapped_buffers;
	std::map<void*, int> ptrs;
	std::vector<RecordedRegion> recorded_zero_regions;
	Error Release(int) override
	{
		// Verify fes_pr_control is FROZEN when releasing the HPS window!
		assert((endpoint.registers[FesDe25PrControlStatusOffset] & FesDe25PrControlStatusFrozen) != 0);
		++releases;
		return {};
	}
	void Close(int) override {}
};

void SessionLifecycleTests()
{
	BundleDir b;
	b.Materialize();
	std::unique_ptr<De25HdmiPrShellBundle> bundle;
	assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	std::array<std::uint32_t, 4> build_words{};
	assert(bundle->ControlBuildWords(&build_words).ok());

	const char* tmp = std::getenv("TMPDIR");
	std::string pattern = (tmp && *tmp ? tmp : "/tmp");
	pattern += "/fes-pr-session-XXXXXX";
	std::vector<char> buf(pattern.begin(), pattern.end());
	buf.push_back('\0');
	const std::string root = mkdtemp(buf.data());
	De25FpgaTestPaths paths{
		root + "/config", root + "/firmware", root + "/state", root + "/search",
		root + "/lease", root + "/record", root + "/notes", root + "/lib-fw", {}
	};
	for (const auto& p : {paths.config, paths.config + "/device-tree", paths.config + "/device-tree/overlays",
		paths.firmware, paths.default_firmware})
		assert(!mkdir(p.c_str(), 0700));
	Put(paths.state, "unknown\n");
	Put(paths.search, "\n");
	Put(paths.notes, "test kernel notes");
	Put(paths.record,
		"{\"classification\":\"de25-owner-candidate\",\"kernel\":\"6.12.11-fes-de25-owner\","
		"\"programming_contract\":\"de25-hps-first-retained-v1\","
		"\"kernel_notes_sha256\":\"" + ShaHex("test kernel notes") + "\","
		"\"hdmi_pr_shell_contract\":\"de25-hdmi-pr-shell-v1\"}");
	assert(!chmod(paths.record.c_str(), 0644));
	int lease = open(paths.lease.c_str(), O_RDWR | O_CREAT | O_CLOEXEC, 0600);
	assert(lease >= 0 && !flock(lease, LOCK_EX | LOCK_NB));

	Time clk;
	mister_test::de25_pr::Endpoint endpoint;
	SessionMmioOps mmio_ops(endpoint);
	SessionOps ops(paths, clk, endpoint);
	ops.startup = &mmio_ops;
	ops.control_build_id = bundle->control_build_id;
	ops.expected_base = b.shell_bytes;
	ops.expected_persona = b.specs[0].bytes;
	ops.loaded_hw_persona = b.specs[0].hardware_id;

	mister_test::de25_menu::Operations menu_ops;
	LinuxDe25Menu menu(clk, menu_ops);
	LinuxDe25FpgaManager fpga(clk, lease, paths, ops, &menu);

	// Also verify FreezeTwoTierSlot failure before Start().
	assert(!fpga.FreezeTwoTierSlot(500).error.ok());

	StubScanout scanout;
	StubWindowOps win_ops(endpoint, build_words);
	De25HpsWindow window(win_ops);
	MockBridgePhysMmio phys_gp;
	De25PrBridgeMmio bridge_gp(phys_gp);
	FesGp gp(bridge_gp, clk, FesGpTransport::de25_pr_bridge);
	De25HdmiPrShellSession session(clk, fpga, scanout, &window, &gp);

	// 1. Start (loads shell + idle, enables continuous scanout).
	assert(session.Start(*bundle, clk.NowMs() + 500).ok());
	assert(session.Status().active && session.Status().scanout_active);
	assert(session.Status().active_persona_id == 0xc0030001u && session.Status().hot_swap_count == 0);
	assert(scanout.binds == 1 && scanout.enables == 1 && scanout.revokes == 0);

	// Freeze idempotency check directly on FpgaManager.
	assert(fpga.FreezeTwoTierSlot(clk.NowMs() + 500).error.ok());
	assert(fpga.TwoTierStatus().slot_frozen);
	assert(fpga.FreezeTwoTierSlot(clk.NowMs() + 500).error.ok());

	// Frame submission on active scanout.
	assert(session.SubmitScanoutFrame(0, 1, clk.NowMs() + 500).ok());
	MenuDisplayInfo minfo;
	assert(session.PollScanout(clk.NowMs() + 500, &minfo).ok() && minfo.displayed_sequence == 1);

	// 2. SwitchPersona -> zx81 (no HPS DDR window, scanout stays live!).
	ops.expected_persona = b.specs[1].bytes;
	ops.loaded_hw_persona = b.specs[1].hardware_id;
	phys_gp.capabilities = 0x0001u;
	phys_gp.ack = false;
	std::uint16_t caps = 0;
	assert(session.SwitchPersona("zx81", false, clk.NowMs() + 500, &caps).ok());
	assert(caps == 0x0001u && session.Status().core_running && !session.Status().window_open);
	assert(session.Status().active_persona_id == 0xc0030002u && scanout.revokes == 0);
	assert(phys_gp.running);

	// 3. StopToIdle (holds core reset cleanly, restores idle, scanout stays live).
	ops.expected_persona = b.specs[0].bytes;
	ops.loaded_hw_persona = b.specs[0].hardware_id;
	assert(session.StopToIdle(clk.NowMs() + 500).ok());
	assert(!phys_gp.running && !session.Status().core_running && scanout.revokes == 0);

	// 4. SwitchPersona -> 486sx (requires HPS DDR window; granted while FROZEN!).
	ops.expected_persona = b.specs[2].bytes;
	ops.loaded_hw_persona = b.specs[2].hardware_id;
	phys_gp.capabilities = 0x0013u;
	phys_gp.ack = false; // Simulate persona resetting GPI ACK while static GPO kept old bit!
	assert(session.SwitchPersona("fes.pc386", true, clk.NowMs() + 500, &caps).ok());
	assert(caps == 0x0013u && session.Status().window_open && window.IsOpen());
	assert(win_ops.allocates == 1 && scanout.revokes == 0 && phys_gp.running);

	// 5. StopToIdle (holds core reset, freezes PR slot, releases HPS DDR window, swaps to idle).
	ops.expected_persona = b.specs[0].bytes;
	ops.loaded_hw_persona = b.specs[0].hardware_id;
	assert(session.StopToIdle(clk.NowMs() + 500).ok());
	assert(!window.IsOpen() && !session.Status().window_open && win_ops.releases == 1);
	assert(scanout.revokes == 0 && !phys_gp.running);

	// 6. Shutdown with a live window also freezes before retiring media.
	ops.expected_persona = b.specs[2].bytes;
	ops.loaded_hw_persona = b.specs[2].hardware_id;
	phys_gp.capabilities = 0x0013u;
	phys_gp.ack = false;
	assert(session.SwitchPersona("fes.pc386", true, clk.NowMs() + 500, &caps).ok());
	bool retired_during_shutdown = false;
	assert(session.Shutdown(clk.NowMs() + 500, [&] {
		assert(!phys_gp.running && window.IsOpen());
		assert(fpga.TwoTierStatus().slot_frozen);
		assert(window.WaitForQuiesce(clk, clk.NowMs() + 500).ok());
		retired_during_shutdown = true;
		return Error{};
	}).ok());
	assert(retired_during_shutdown);
	assert(!session.Status().active && scanout.revokes == 1 && !fpga.TwoTierStatus().persistent_shell_active);

	// 7. Partial Start failure after Bind still revokes scanout on Shutdown.
	{
		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		StubScanout partial_scanout;
		partial_scanout.fail_configure = true;
		De25HdmiPrShellSession failed_session(clk, fpga, partial_scanout, &window, &gp);
		assert(!failed_session.Start(*bundle, clk.NowMs() + 500).ok());
		assert(failed_session.Status().poisoned && !failed_session.Status().scanout_active);
		assert(partial_scanout.revokes == 0);
		assert(failed_session.Shutdown(clk.NowMs() + 500).ok());
		assert(partial_scanout.revokes == 1 && !fpga.TwoTierStatus().persistent_shell_active);
	}

	close(lease);
	std::string cmd = "rm -rf -- '" + root + "'";
	assert(!std::system(cmd.c_str()));
	std::cout << "De25HdmiPrShellSession lifecycle & frozen window grant/release pass\n";
}

void PersonaDriverTests()
{
	struct PersonaMockBridge final : Mmio {
		std::uint32_t gpo = 0x80000000u;
		bool ack = false;
		std::uint16_t abi_tag = FesComputerAbiTag;
		std::uint16_t abi_minor = 1;
		std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 |
			FesComputerCapabilityKeyboardEvents | FesComputerCapabilityMouseRelative |
			FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMemoryHpsDdr |
			FesComputerCapabilityVideoSessionDisplay | FesComputerCapabilityMediaAtaDisk |
			FesComputerCapabilityPersistenceWords | FesComputerCapabilityRtcWallClock |
			FesComputerCapabilityPc386Machine | FesComputerCapabilityMediaPcFloppy |
			FesComputerCapabilityMediaAtapiCd;
		std::uint32_t build_lo = 0xc0030003u;
		bool running = false;
		bool wall_clock_set = false;
		std::uint16_t wall_clock_year = 0;
		bool menu_control_seen = false;
		bool keyboard_matrix_seen = false;
		bool buttons_seen = false;
		std::uint16_t last_buttons = 0;
		std::uint32_t media_min_bytes = 1u;
		std::uint32_t media_max_bytes = 16384u;
		std::uint32_t firmware_bytes = 0;
		std::uint16_t firmware_state = FesFirmwareUploadStateEmpty;
		std::uint32_t firmware_received = 0;
		std::uint32_t firmware_upload_words = 0;
		bool firmware_cmd_err = false;
		std::uint16_t snapshot_flags = 0;
		bool snapshot_resumed = false;

		Error Read32(std::uint32_t addr, std::uint32_t* val) override
		{
			const std::uint32_t off = addr - De25ComputerCpuBase;
			if (off == 0x00u) { *val = gpo; return {}; }
			if (off == 0x08u) { *val = 0x7u; return {}; }
			if (off != 0x04u) { *val = 0; return {}; }
			const std::uint8_t opcode = static_cast<std::uint8_t>((gpo & FesComputerOpcodeMask) >> 24);
			const std::uint8_t index = static_cast<std::uint8_t>((gpo & FesComputerIndexMask) >> 16);
			const std::uint16_t arg = static_cast<std::uint16_t>(gpo & FesComputerArgumentMask);
			std::uint16_t rsp = 0;
			bool err = false;
			if (opcode == FesComputerOpcodeIdentity) {
				if (index == FesComputerIdentityMagic0Index) rsp = static_cast<std::uint16_t>(FesComputerIdentityMagic0);
				else if (index == FesComputerIdentityMagic1Index) rsp = static_cast<std::uint16_t>(FesComputerIdentityMagic1);
				else if (index == FesComputerIdentityTransportMajorIndex) rsp = static_cast<std::uint16_t>(FesComputerTransportMajor);
				else if (index == FesComputerIdentityTransportMinorIndex) rsp = static_cast<std::uint16_t>(FesComputerTransportMinor);
				else if (index == FesComputerIdentityAbiTagIndex) rsp = abi_tag;
				else if (index == FesComputerIdentityAbiMajorIndex) rsp = 1;
				else if (index == FesComputerIdentityAbiMinorIndex) rsp = abi_minor;
				else if (index == FesComputerIdentityCapabilitiesIndex) rsp = static_cast<std::uint16_t>(caps);
				else if (index == FesComputerIdentityCapabilitiesHighIndex && abi_tag == FesComputerAbiTag)
					rsp = static_cast<std::uint16_t>(caps >> 16);
				else if (index >= FesComputerIdentityBuildIDStartIndex && index < FesComputerIdentityBuildIDStartIndex + 6) rsp = 0;
				else if (index == FesComputerIdentityBuildIDStartIndex + 6)
					rsp = static_cast<std::uint16_t>(((build_lo >> 24) & 0xffu) | (((build_lo >> 16) & 0xffu) << 8));
				else if (index == FesComputerIdentityBuildIDStartIndex + 7)
					rsp = static_cast<std::uint16_t>(((build_lo >> 8) & 0xffu) | ((build_lo & 0xffu) << 8));
				else err = true;
			} else if (opcode == FesComputerOpcodeExecution && index == FesComputerControlIndex) {
				if (arg == FesComputerExecutionHoldReset) running = false;
				else if (arg == FesComputerExecutionRelease) running = true;
				else err = true;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeMediaInfo) {
				const std::uint8_t field = index & 7u;
				if (field == FesComputerMediaInfoMinLoField) rsp = static_cast<std::uint16_t>(media_min_bytes);
				else if (field == FesComputerMediaInfoMinHiField) rsp = static_cast<std::uint16_t>(media_min_bytes >> 16);
				else if (field == FesComputerMediaInfoMaxLoField) rsp = static_cast<std::uint16_t>(media_max_bytes);
				else if (field == FesComputerMediaInfoMaxHiField) rsp = static_cast<std::uint16_t>(media_max_bytes >> 16);
				else if (field == FesComputerMediaInfoChunkMaxField) rsp = FesComputerMediaChunkMaxBytes;
				else if (field == FesComputerMediaInfoStateField) rsp = FesComputerMediaStateEmpty;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesFirmwareUploadOpcodeInfo && firmware_bytes > 0) {
				if (index == FesFirmwareUploadInfoBytesLow) rsp = static_cast<std::uint16_t>(firmware_bytes);
				else if (index == FesFirmwareUploadInfoBytesHigh) rsp = static_cast<std::uint16_t>(firmware_bytes >> 16);
				else if (index == FesFirmwareUploadInfoState) rsp = firmware_state;
				else if (index == FesFirmwareUploadInfoReceivedLow) rsp = static_cast<std::uint16_t>(firmware_received);
				else if (index == FesFirmwareUploadInfoReceivedHigh) rsp = static_cast<std::uint16_t>(firmware_received >> 16);
				else { err = true; rsp = FesComputerErrorInvalidOpcode; }
			} else if (abi_tag == FesComputerAbiTag && opcode == FesFirmwareUploadOpcodeBegin && firmware_bytes > 0) {
				err = firmware_cmd_err;
				if (err) rsp = FesComputerErrorInvalidState;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesFirmwareUploadOpcodeData && firmware_bytes > 0) {
				err = firmware_cmd_err;
				if (err) rsp = FesComputerErrorInvalidState;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesFirmwareUploadOpcodeCommit && firmware_bytes > 0) {
				err = firmware_cmd_err;
				if (err) rsp = FesComputerErrorInvalidState;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeMediaSnapshotInfo) {
				if (index == 0) rsp = snapshot_flags;
				else rsp = 0;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeMediaSnapshotControl) {
				if (index == 0 && arg == FesComputerMediaSnapshotResume) {
					snapshot_flags = static_cast<std::uint16_t>(snapshot_flags & ~FesComputerMediaSnapshotFrozenMask);
					snapshot_resumed = true;
				} else {
					err = true;
					rsp = FesComputerErrorInvalidState;
				}
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeDiskInfo) {
				if (index == 0) rsp = static_cast<std::uint16_t>(FesComputerAtaDiskMinBytes & 0xffffu);
				else if (index == 1) rsp = static_cast<std::uint16_t>(FesComputerAtaDiskMinBytes >> 16);
				else if (index == 2) rsp = static_cast<std::uint16_t>(FesDe25AtaPagedMaxBytes & 0xffffu);
				else if (index == 3) rsp = static_cast<std::uint16_t>(FesDe25AtaPagedMaxBytes >> 16);
				else if (index == 4) rsp = FesComputerAtaDiskChunkSectors;
				else if (index == 5) rsp = FesComputerMediaStateEmpty;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeDataInfo) {
				const bool pcxt = (caps & FesComputerCapabilityPcxtMachine) != 0;
				const std::uint16_t vals[] = {
					static_cast<std::uint16_t>(pcxt ? FesComputerPcxtMachineWordCount : FesComputerPc386MachineWordCount),
					static_cast<std::uint16_t>(pcxt ? FesComputerPcxtMachineTag : FesComputerPc386MachineTag),
					1, 0
				};
				rsp = index < 4 ? vals[index] : 0;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeWallClock) {
				if (index == FesComputerWallClockYearWord) wall_clock_year = arg;
				wall_clock_set = true;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeMenuControl) {
				menu_control_seen = true;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeControllerButtons) {
				buttons_seen = true;
				last_buttons = arg;
			} else if (abi_tag == FesComputerAbiTag && opcode == FesComputerOpcodeKeyboardHid) {
				keyboard_matrix_seen = true;
			} else if (abi_tag == FesApplicationAbiTag && opcode == FesApplicationOpcodeControllerButtons) {
				buttons_seen = true;
				last_buttons = arg;
			} else if (abi_tag == FesApplicationAbiTag && opcode == FesApplicationOpcodeControllerKeypad) {
				buttons_seen = true;
			} else if (abi_tag == FesSimpleComputerAbiTag && opcode == FesSimpleComputerOpcodeKeyboard) {
				keyboard_matrix_seen = true;
			} else if ((abi_tag == FesApplicationAbiTag || abi_tag == FesSimpleComputerAbiTag) &&
				opcode == FesSimpleComputerOpcodeMediaStreamInfo) {
				const std::uint16_t vals[] = {1, 0, 32768u, 0, FesSimpleComputerMediaStreamChunkMaxBytes};
				rsp = index < 5 ? vals[index] : 0;
			} else if (abi_tag == FesGpAbiTag && opcode == FesGpOpcodeDataInfo) {
				const std::uint16_t vals[] = {FesGpPongProgressWordCount, FesGpPongProgressTag, 1, 0};
				rsp = index < 4 ? vals[index] : 0;
			} else if (opcode == FesGpOpcodeButtons) {
				buttons_seen = true;
				last_buttons = arg;
				rsp = (abi_tag == FesApplicationAbiTag) ? 0 : arg;
			} else {
				err = true;
				rsp = FesComputerErrorInvalidOpcode;
			}
			*val = FesComputerSignature | (ack ? FesComputerAckMask : 0u) | (err ? FesComputerErrorMask : 0u) | rsp;
			return {};
		}

		Error Write32(std::uint32_t addr, std::uint32_t val) override
		{
			if (addr != De25ComputerCpuBase) return {ErrorCode::io_failed, "bad write", "test"};
			gpo = val;
			ack = (val & FesComputerRequestMask) != 0;
			const std::uint8_t opcode = static_cast<std::uint8_t>((val & FesComputerOpcodeMask) >> 24);
			const std::uint8_t index = static_cast<std::uint8_t>((val & FesComputerIndexMask) >> 16);
			firmware_cmd_err = false;
			if (abi_tag == FesComputerAbiTag && firmware_bytes > 0) {
				if (opcode == FesFirmwareUploadOpcodeBegin) {
					if (running) {
						firmware_cmd_err = true;
					} else if (index == 0) {
						firmware_state = FesFirmwareUploadStateLoading;
						firmware_received = 0;
						firmware_upload_words = 0;
					}
				} else if (opcode == FesFirmwareUploadOpcodeData) {
					if (firmware_state != FesFirmwareUploadStateLoading) {
						firmware_cmd_err = true;
					} else {
						firmware_received = std::min(firmware_bytes, firmware_received + 2u);
						++firmware_upload_words;
					}
				} else if (opcode == FesFirmwareUploadOpcodeCommit) {
					if (firmware_state != FesFirmwareUploadStateLoading || firmware_received != firmware_bytes) {
						firmware_cmd_err = true;
					} else {
						firmware_state = FesFirmwareUploadStateReady;
					}
				}
			}
			return {};
		}
	};

	BundleDir b;
	b.specs.push_back({"pong", "fes.pong", "persona_pong.rbf", 0xc0030004u, "pong-persona-bytes"});
	b.specs.push_back({"riscv", "fes.riscv", "persona_riscv.rbf", 0xc0030005u, "riscv-persona-bytes"});
	b.specs.push_back({"spectrum", "fes.spectrum", "persona_spectrum.rbf", 0xc0030006u, "spectrum-persona-bytes"});
	b.specs.push_back({"c64", "fes.c64", "persona_c64.rbf", 0xc0030007u, "c64-persona-bytes"});
	b.specs.push_back({"pcxt", "fes.pcxt-dos", "persona_pcxt.rbf", 0xc0030008u, "pcxt-persona-bytes"});
	b.specs.push_back({"atari_st", "fes.atari-st", "persona_atari_st.rbf", 0xc0030009u, "atari-st-persona-bytes"});
	b.specs.push_back({"apple2", "fes.apple2", "persona_apple2.rbf", 0xc003000au, "apple2-persona-bytes"});
	b.specs.push_back({"pc286", "fes.pc286", "persona_pc286.rbf", 0xc003000bu, "pc286-persona-bytes"});
	b.specs.push_back({"sg1000", "fes.sg1000", "persona_sg1000.rbf", 0xc003000cu, "sg1000-persona-bytes"});
	b.specs.push_back({"coleco", "fes.coleco", "persona_coleco.rbf", 0xc003000du, "coleco-persona-bytes"});
	b.specs.push_back({"sms", "fes.sms", "persona_sms.rbf", 0xc003000eu, "sms-persona-bytes"});
	b.Materialize();
	std::unique_ptr<De25HdmiPrShellBundle> bundle;
	assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	std::array<std::uint32_t, 4> build_words{};
	assert(bundle->ControlBuildWords(&build_words).ok());

	const char* tmp = std::getenv("TMPDIR");
	std::string pattern = (tmp && *tmp ? tmp : "/tmp");
	pattern += "/fes-pr-drv-XXXXXX";
	std::vector<char> root_buf(pattern.begin(), pattern.end());
	root_buf.push_back('\0');
	const std::string root = mkdtemp(root_buf.data());
	De25FpgaTestPaths paths{
		root + "/config", root + "/firmware", root + "/state", root + "/search",
		root + "/lease", root + "/record", root + "/notes", root + "/lib-fw", {}
	};
	for (const auto& p : {paths.config, paths.config + "/device-tree", paths.config + "/device-tree/overlays",
		paths.firmware, paths.default_firmware})
		assert(!mkdir(p.c_str(), 0700));
	Put(paths.state, "unknown\n");
	Put(paths.search, "\n");
	Put(paths.notes, "test kernel notes");
	Put(paths.record,
		"{\"classification\":\"de25-owner-candidate\",\"kernel\":\"6.12.11-fes-de25-owner\","
		"\"programming_contract\":\"de25-hps-first-retained-v1\","
		"\"kernel_notes_sha256\":\"" + ShaHex("test kernel notes") + "\","
		"\"hdmi_pr_shell_contract\":\"de25-hdmi-pr-shell-v1\"}");
	assert(!chmod(paths.record.c_str(), 0644));
	int lease = open(paths.lease.c_str(), O_RDWR | O_CREAT | O_CLOEXEC, 0600);
	assert(lease >= 0 && !flock(lease, LOCK_EX | LOCK_NB));

	Time clk;
	mister_test::de25_pr::Endpoint endpoint;
	SessionMmioOps mmio_ops(endpoint);
	SessionOps ops(paths, clk, endpoint);
	ops.startup = &mmio_ops;
	ops.expected_base = b.shell_bytes;
	ops.expected_persona = b.specs[0].bytes;
	ops.loaded_hw_persona = b.specs[0].hardware_id;
	ops.control_build_id = bundle->control_build_id;
	mister_test::de25_menu::Operations menu_ops;
	LinuxDe25Menu menu(clk, menu_ops);
	LinuxDe25FpgaManager fpga(clk, lease, paths, ops, &menu);
	StubScanout scanout;
	StubWindowOps win_ops(endpoint, build_words);
	De25HpsWindow window(win_ops);
	DiskWindow disk_window(window);

	PersonaMockBridge phys_gp;
	De25PrBridgeMmio bridge_gp(phys_gp);
	FesGp gp(bridge_gp, clk, FesGpTransport::de25_pr_bridge);
	FesGpCoreDriver drv(gp);
	De25HdmiPrShellSession session(clk, fpga, scanout, &window, &gp, &drv, &disk_window);

	assert(session.Start(*bundle, clk.NowMs() + 500).ok());

	// 1. Discover failure on build_id mismatch & missing HPS window.
	{
		const auto* p486 = bundle->FindPersona("486sx");
		CoreDescriptor bad_desc;
		assert(DiscoverDe25PrPersonaDescriptor(gp, *p486, false, clk.NowMs() + 500, &bad_desc).code == ErrorCode::invalid_request);
		phys_gp.build_lo = 0xdeadbeefu;
		assert(DiscoverDe25PrPersonaDescriptor(gp, *p486, true, clk.NowMs() + 500, &bad_desc).code == ErrorCode::core_mismatch);
		phys_gp.build_lo = 0xc0030003u;
	}

	// 2. 486sx persona with HPS window: Identify + RAM/VRAM zeroing + RTC + Start, NO MenuControl!
	ops.expected_persona = b.specs[2].bytes;
	ops.loaded_hw_persona = b.specs[2].hardware_id;
	std::uint16_t caps = 0;
	CoreDescriptor active_desc;
	std::uint32_t caps32 = 0;
	assert(session.SwitchPersona("486sx", true, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(!phys_gp.menu_control_seen);
	assert(phys_gp.running && phys_gp.wall_clock_set && phys_gp.wall_clock_year >= kWallClockSyncedFloorYear);
	assert(drv.Pc386MachineCapable() && drv.AtaDiskCapable() && drv.PcFloppyCapable() && drv.WallClockCapable());
	assert(De25Declares(active_desc, FesComputerInterfaceMediaAtapiCdID));
	assert(DeclaresDe25AtaPaged(active_desc) && DeclaresDe25HpsWindow(active_desc));
	assert(!De25Declares(active_desc, FesComputerInterfaceVideoSessionDisplayID));
	assert(drv.AtaDiskMaxBytes() == FesDe25AtaPagedMaxBytes);
	assert(active_desc.core.id == "fes.pc386" && active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 1);
	assert(win_ops.recorded_zero_regions.size() == 10);
	for (std::size_t at = 0; at < 8; ++at) {
		const auto& reg = win_ops.recorded_zero_regions[at];
		assert(reg.offset == 0x04000000u + (at << 22) && reg.bytes == 4u << 20 && reg.all_zero);
	}
	assert(win_ops.recorded_zero_regions[8].offset == 0x00800000u &&
		win_ops.recorded_zero_regions[8].bytes == 256u << 10 &&
		win_ops.recorded_zero_regions[8].all_zero);
	assert(win_ops.recorded_zero_regions[9].offset == 0x02500000u &&
		win_ops.recorded_zero_regions[9].bytes == 4u << 10 &&
		win_ops.recorded_zero_regions[9].all_zero);
	assert(session.ActiveDescriptor(&active_desc));

	// 3. zx81 persona: media unit 0 discovered, keyboard HID works.
	ops.expected_persona = b.specs[1].bytes;
	ops.loaded_hw_persona = b.specs[1].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = 0x680fu;
	phys_gp.build_lo = 0xc0030002u;
	phys_gp.ack = false;
	assert(session.SwitchPersona("zx81", false, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(!De25Declares(active_desc, FesComputerInterfaceVideoSessionDisplayID));
	assert(caps32 == 0x680fu && drv.TapeWriteCapable() && drv.media_units().size() == 1);
	assert(drv.media_units()[0].unit == 0 && drv.media_units()[0].max_bytes == 16384);
	KeyboardHidRows rows{};
	rows[1] = 1u;
	assert(drv.SetKeyboardHid(rows, clk.NowMs() + 500).ok() && phys_gp.keyboard_matrix_seen);

	// 4. pong (fes.simple-game) & riscv (fes.application): gamepad SetButtons works.
	ops.expected_persona = b.specs[3].bytes;
	ops.loaded_hw_persona = b.specs[3].hardware_id;
	phys_gp.abi_tag = FesGpAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = 0x000fu;
	phys_gp.build_lo = 0xc0030004u;
	phys_gp.ack = false;
	phys_gp.buttons_seen = false;
	assert(session.SwitchPersona("pong", false, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(active_desc.abi.id == FesGpABIID);
	CoreDriverContext ctx;
	ctx.descriptor = &active_desc;
	ctx.expected_core = "fes.pong";
	assert(drv.SetButtons(ctx, FesGpButtonUp, clk.NowMs() + 500).error.ok());
	assert(phys_gp.buttons_seen && phys_gp.last_buttons == FesGpButtonUp);

	ops.expected_persona = b.specs[4].bytes;
	ops.loaded_hw_persona = b.specs[4].hardware_id;
	phys_gp.abi_tag = FesApplicationAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = 0x0003u;
	phys_gp.build_lo = 0xc0030005u;
	phys_gp.ack = false;
	phys_gp.buttons_seen = false;
	assert(session.SwitchPersona("riscv", false, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(active_desc.abi.id == FesApplicationABIID);
	ctx.expected_core = "fes.riscv";
	assert(drv.SetButtons(ctx, FesGpButtonStart, clk.NowMs() + 500).error.ok());
	assert(phys_gp.buttons_seen && phys_gp.last_buttons == FesGpButtonStart);

	// 4b. spectrum persona: upfront firmware validation preserves running riscv persona
	// before freezing the PR slot, then valid 16 KiB upload + 128 KiB M20K store succeed.
	const std::string bad_fw = root + "/spectrum-short.rom";
	{
		std::vector<unsigned char> bad(1024u, 0x11u);
		std::ofstream fw_out(bad_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(bad.data()), static_cast<std::streamsize>(bad.size()));
		assert(fw_out.good());
	}
	const std::uint64_t swaps_before_fw_err = session.Status().hot_swap_count;
	for (const std::string& invalid_path :
		{std::string(), std::string("relative.rom"), root + "/missing.rom", bad_fw}) {
		const Error no_fw = session.SwitchPersona(
			"spectrum", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, invalid_path);
		assert(no_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[4].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_fw_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.riscv");
	}
	ops.expected_persona = b.specs[5].bytes;
	ops.loaded_hw_persona = b.specs[5].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaSpectrumTape;
	phys_gp.build_lo = 0xc0030006u;
	phys_gp.ack = false;
	phys_gp.media_max_bytes = 131072u;
	phys_gp.firmware_bytes = 16384u;
	phys_gp.firmware_state = FesFirmwareUploadStateEmpty;
	phys_gp.firmware_received = 0;
	phys_gp.firmware_upload_words = 0;
	const std::string spec_fw = root + "/spectrum-48k.rom";
	{
		std::vector<unsigned char> rom(16384u, 0x5au);
		std::ofstream fw_out(spec_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(rom.data()), static_cast<std::streamsize>(rom.size()));
		assert(fw_out.good());
	}
	assert(session.SwitchPersona("spectrum", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, spec_fw).ok());
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 0);
	assert(drv.FirmwareUploadDeclared() && De25Declares(active_desc, kFirmwareUploadInterfaceID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaSpectrumTapeID));
	assert(De25Declares(active_desc, "fes.media.spectrum-snapshot"));
	assert(phys_gp.firmware_state == FesFirmwareUploadStateReady && phys_gp.firmware_received == 16384u);
	assert(phys_gp.firmware_upload_words == 8192u && phys_gp.running);
	assert(drv.media_units().size() == 1 && drv.media_units()[0].unit == 0 && drv.media_units()[0].max_bytes == 131072u);

	// 4c. c64 persona: upfront 36 KiB firmware validation preserves running spectrum persona
	// before freezing the PR slot, then valid 36 KiB upload + 174,848 B M20K store succeed.
	const std::string bad_c64_fw = root + "/c64-short.rom";
	{
		std::vector<unsigned char> bad(16384u, 0x22u);
		std::ofstream fw_out(bad_c64_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(bad.data()), static_cast<std::streamsize>(bad.size()));
		assert(fw_out.good());
	}
	const std::uint64_t swaps_before_c64_err = session.Status().hot_swap_count;
	for (const std::string& invalid_path :
		{std::string(), std::string("relative.bin"), root + "/missing.bin", bad_c64_fw}) {
		const Error no_fw = session.SwitchPersona(
			"c64", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, invalid_path);
		assert(no_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[5].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_c64_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.spectrum");
	}
	ops.expected_persona = b.specs[6].bytes;
	ops.loaded_hw_persona = b.specs[6].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaC64Disk;
	phys_gp.build_lo = 0xc0030007u;
	phys_gp.ack = false;
	phys_gp.media_min_bytes = FesComputerC64DiskBytes;
	phys_gp.media_max_bytes = FesComputerC64DiskBytes;
	phys_gp.firmware_bytes = 36864u;
	phys_gp.firmware_state = FesFirmwareUploadStateEmpty;
	phys_gp.firmware_received = 0;
	phys_gp.firmware_upload_words = 0;
	const std::string c64_fw = root + "/c64-pal.bin";
	{
		std::vector<unsigned char> rom(36864u, 0x6bu);
		std::ofstream fw_out(c64_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(rom.data()), static_cast<std::streamsize>(rom.size()));
		assert(fw_out.good());
	}
	assert(session.SwitchPersona("c64", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, c64_fw).ok());
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 0);
	assert(drv.FirmwareUploadDeclared() && De25Declares(active_desc, kFirmwareUploadInterfaceID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaC64DiskID));
	assert(phys_gp.firmware_state == FesFirmwareUploadStateReady && phys_gp.firmware_received == 36864u);
	assert(phys_gp.firmware_upload_words == 18432u && phys_gp.running);
	assert(drv.media_units().size() == 1 && drv.media_units()[0].unit == 0 && drv.media_units()[0].max_bytes == 174848u);
	phys_gp.firmware_bytes = 0;

	// 4d. pcxt persona: upfront 73,728-byte firmware validation + HPS window requirement
	// before freezing the PR slot, then fes.computer 1.1 upload and capability discovery.
	const std::uint64_t swaps_before_pcxt_err = session.Status().hot_swap_count;
	for (const std::string& invalid_path :
		{std::string(), std::string("relative.bin"), root + "/missing.bin", spec_fw}) {
		const Error no_fw = session.SwitchPersona(
			"pcxt", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, invalid_path);
		assert(no_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[6].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_pcxt_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.c64");
	}
	ops.expected_persona = b.specs[7].bytes;
	ops.loaded_hw_persona = b.specs[7].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 1;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityAudioPcmS16Stereo48k |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaPcxtFloppy |
		FesComputerCapabilityMediaPcxtFloppyWrite | FesComputerCapabilityPersistenceWords |
		FesComputerCapabilityPcxtMachine;
	phys_gp.build_lo = 0xc0030008u;
	phys_gp.ack = false;
	phys_gp.media_min_bytes = FesComputerPcxtFloppyBytes;
	phys_gp.media_max_bytes = FesComputerPcxtFloppyBytes;
	phys_gp.firmware_bytes = 73728u;
	phys_gp.firmware_state = FesFirmwareUploadStateEmpty;
	phys_gp.firmware_received = 0;
	phys_gp.firmware_upload_words = 0;
	const std::string pcxt_fw = root + "/pcxt-bios-fonts.rom";
	{
		std::vector<unsigned char> rom(73728u, 0x3cu);
		std::ofstream fw_out(pcxt_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(rom.data()), static_cast<std::streamsize>(rom.size()));
		assert(fw_out.good());
	}
	assert(session.SwitchPersona("pcxt", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, pcxt_fw).ok());
	assert(active_desc.core.system == "pcxt-dos");
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 1);
	assert(drv.FirmwareUploadDeclared() && De25Declares(active_desc, kFirmwareUploadInterfaceID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaPcxtFloppyID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaPcxtFloppyWriteID));
	assert(De25Declares(active_desc, FesComputerInterfacePcxtMachineID));
	assert(De25Declares(active_desc, kDe25HpsWindowInterfaceID));
	assert(phys_gp.firmware_state == FesFirmwareUploadStateReady && phys_gp.firmware_received == 73728u);
	assert(phys_gp.firmware_upload_words == 36864u && phys_gp.running && session.Status().window_open && window.IsOpen());
	phys_gp.firmware_bytes = 0;

	// 4e. atari_st persona: upfront 192 KiB firmware validation preserves running pcxt persona
	// before freezing the PR slot, then valid 192 KiB upload + HPS DDR window + ST floppy work.
	const std::string bad_st_fw = root + "/atari-st-short.rom";
	{
		std::vector<unsigned char> bad(65536u, 0x33u);
		std::ofstream fw_out(bad_st_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(bad.data()), static_cast<std::streamsize>(bad.size()));
		assert(fw_out.good());
	}
	const std::uint64_t swaps_before_st_err = session.Status().hot_swap_count;
	for (const std::string& invalid_path :
		{std::string(), std::string("relative.img"), root + "/missing.img", bad_st_fw}) {
		const Error no_fw = session.SwitchPersona(
			"atari_st", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, invalid_path);
		assert(no_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[7].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_st_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.pcxt-dos");
	}
	ops.expected_persona = b.specs[8].bytes;
	ops.loaded_hw_persona = b.specs[8].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaAtariStFloppy |
		FesComputerCapabilityMouseRelative | FesComputerCapabilityMediaAtariStFloppyWrite |
		FesComputerCapabilityMediaAtariStFloppyGeometry | FesComputerCapabilityMemoryHpsDdr;
	phys_gp.build_lo = 0xc0030009u;
	phys_gp.ack = false;
	phys_gp.media_min_bytes = 368640u;
	phys_gp.media_max_bytes = 839680u;
	phys_gp.firmware_bytes = 196608u;
	phys_gp.firmware_state = FesFirmwareUploadStateEmpty;
	phys_gp.firmware_received = 0;
	phys_gp.firmware_upload_words = 0;
	const std::string st_fw = root + "/etos192us.img";
	{
		std::vector<unsigned char> rom(196608u, 0x4eu);
		std::ofstream fw_out(st_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(rom.data()), static_cast<std::streamsize>(rom.size()));
		assert(fw_out.good());
	}
	assert(session.SwitchPersona("atari_st", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, st_fw).ok());
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 0);
	assert(active_desc.core.system == "atari-st");
	assert(drv.FirmwareUploadDeclared() && De25Declares(active_desc, kFirmwareUploadInterfaceID));
	assert(DeclaresDe25HpsWindow(active_desc));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaAtariStFloppyID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaAtariStFloppyWriteID));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaAtariStFloppyGeometryID));
	assert(phys_gp.firmware_state == FesFirmwareUploadStateReady && phys_gp.firmware_received == 196608u);
	assert(phys_gp.firmware_upload_words == 98304u && phys_gp.running);
	assert(drv.media_units().size() == 1 && drv.media_units()[0].unit == 0 && drv.media_units()[0].max_bytes == 839680u);
	phys_gp.firmware_bytes = 0;

	// 4f. apple2 persona: upfront 16 KiB firmware validation preserves running atari_st persona
	// before freezing the PR slot, then valid 16 KiB upload + Apple II floppy work.
	const std::string bad_apple2_fw = root + "/apple2-short.rom";
	{
		std::vector<unsigned char> bad(8192u, 0x55u);
		std::ofstream fw_out(bad_apple2_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(bad.data()), static_cast<std::streamsize>(bad.size()));
		assert(fw_out.good());
	}
	const std::uint64_t swaps_before_apple2_err = session.Status().hot_swap_count;
	for (const std::string& invalid_path :
		{std::string(), std::string("relative.rom"), root + "/missing.rom", bad_apple2_fw}) {
		const Error no_fw = session.SwitchPersona(
			"apple2", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, invalid_path);
		assert(no_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[8].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_apple2_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.atari-st");
	}
	ops.expected_persona = b.specs[9].bytes;
	ops.loaded_hw_persona = b.specs[9].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaApple2Floppy;
	phys_gp.build_lo = 0xc003000au;
	phys_gp.ack = false;
	phys_gp.media_min_bytes = 143360u;
	phys_gp.media_max_bytes = 143360u;
	phys_gp.firmware_bytes = 16384u;
	phys_gp.firmware_state = FesFirmwareUploadStateEmpty;
	phys_gp.firmware_received = 0;
	phys_gp.firmware_upload_words = 0;
	const std::string apple2_fw = root + "/apple2.rom";
	{
		std::vector<unsigned char> rom(16384u, 0x6au);
		std::ofstream fw_out(apple2_fw, std::ios::binary);
		fw_out.write(reinterpret_cast<const char*>(rom.data()), static_cast<std::streamsize>(rom.size()));
		assert(fw_out.good());
	}
	assert(session.SwitchPersona("apple2", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, apple2_fw).ok());
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 0);
	assert(active_desc.core.system == "apple2");
	assert(drv.FirmwareUploadDeclared() && De25Declares(active_desc, kFirmwareUploadInterfaceID));
	assert(!DeclaresDe25HpsWindow(active_desc));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaApple2FloppyID));
	assert(phys_gp.firmware_state == FesFirmwareUploadStateReady && phys_gp.firmware_received == 16384u);
	assert(phys_gp.firmware_upload_words == 8192u && phys_gp.running);
	assert(drv.media_units().size() == 1 && drv.media_units()[0].unit == 0 && drv.media_units()[0].max_bytes == 143360u);
	phys_gp.firmware_bytes = 0;

	// 4g. pc286 persona: built-in M20K BIOS/VGA ROM (no firmware upload), HPS DDR window,
	// fes.computer 1.1 with paged ATA + keyboard events, and non-absolute firmware_path refused.
	{
		const std::uint64_t swaps_before_pc286_err = session.Status().hot_swap_count;
		const Error reject_fw = session.SwitchPersona(
			"pc286", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, "relative.rom");
		assert(reject_fw.code == ErrorCode::invalid_request);
		const auto st_after_reject = session.Status();
		assert(!st_after_reject.poisoned && st_after_reject.core_running);
		assert(st_after_reject.active_persona_id == b.specs[9].hardware_id);
		assert(st_after_reject.hot_swap_count == swaps_before_pc286_err);
		assert(session.ActiveDescriptor(&active_desc) && active_desc.core.id == "fes.apple2");
	}
	ops.expected_persona = b.specs[10].bytes;
	ops.loaded_hw_persona = b.specs[10].hardware_id;
	phys_gp.abi_tag = FesComputerAbiTag;
	phys_gp.abi_minor = 1;
	phys_gp.caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMemoryHpsDdr |
		FesComputerCapabilityVideoSessionDisplay | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityKeyboardEvents;
	phys_gp.build_lo = 0xc003000bu;
	phys_gp.ack = false;
	phys_gp.firmware_bytes = 0;
	bool media_prepared_held = false;
	auto prepare_media = [&](FesGpCoreDriver& held_driver, const CoreDescriptor& desc, std::uint64_t) {
		assert(&held_driver == &drv && desc.core.id == "fes.pc286");
		assert(!phys_gp.running && window.IsOpen());
		assert(held_driver.AtaDiskPagedCapable());
		media_prepared_held = true;
		return Error{};
	};
	assert(session.SwitchPersona("pc286", true, clk.NowMs() + 500, &caps, &active_desc, &caps32, "", prepare_media).ok());
	assert(media_prepared_held);
	assert(active_desc.core.id == "fes.pc286" && active_desc.core.system == "pc286");
	assert(active_desc.abi.id == FesComputerABIID && active_desc.abi.minor == 1);
	assert(caps == 0x3009u && caps32 == 0x01013009u);
	assert(DeclaresDe25HpsWindow(active_desc) && DeclaresDe25AtaPaged(active_desc));
	assert(De25Declares(active_desc, FesComputerInterfaceMediaAtaDiskID));
	assert(De25Declares(active_desc, FesComputerInterfaceKeyboardEventsID));
	assert(!De25Declares(active_desc, FesComputerInterfaceVideoSessionDisplayID));
	assert(!drv.FirmwareUploadDeclared() && drv.AtaDiskCapable() && drv.AtaDiskPagedCapable());
	assert(phys_gp.running);

	// 4h. sg1000, coleco (fes.application 1.0) and sms (fes.simple-computer 1.0):
	// no HPS DDR window or firmware upload; release stays held until cartridge media commits.
	ops.expected_persona = b.specs[11].bytes;
	ops.loaded_hw_persona = b.specs[11].hardware_id;
	phys_gp.abi_tag = FesApplicationAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesApplicationCapabilityVideoFixed720p60 |
		FesApplicationCapabilityMediaBlob | FesApplicationCapabilityAudioPcmS16Stereo48k |
		FesApplicationCapabilityGamepadPorts;
	phys_gp.build_lo = 0xc003000cu;
	phys_gp.ack = false;
	bool media_retired_held = false;
	auto retire_media = [&] {
		assert(!phys_gp.running && window.IsOpen());
		assert(fpga.TwoTierStatus().slot_frozen);
		assert(window.WaitForQuiesce(clk, clk.NowMs() + 500).ok());
		media_retired_held = true;
		return Error{};
	};
	assert(session.SwitchPersona("sg1000", false, clk.NowMs() + 500, &caps, &active_desc, &caps32, "", {}, retire_media).ok());
	assert(media_retired_held);
	assert(active_desc.core.id == "fes.sg1000" && active_desc.core.system == "sg1000");
	assert(active_desc.abi.id == FesApplicationABIID && caps == 0x0036u);
	assert(De25Declares(active_desc, FesApplicationInterfaceMediaBlobID));
	assert(De25Declares(active_desc, FesApplicationInterfaceGamepadPortsID));
	assert(!phys_gp.running);

	ops.expected_persona = b.specs[12].bytes;
	ops.loaded_hw_persona = b.specs[12].hardware_id;
	phys_gp.abi_tag = FesApplicationAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesApplicationCapabilityVideoFixed720p60 |
		FesApplicationCapabilityMediaBlob | FesApplicationCapabilityMediaBlobStream |
		FesApplicationCapabilityAudioPcmS16Stereo48k | FesApplicationCapabilityGamepadPorts |
		FesApplicationCapabilityKeypadPorts;
	phys_gp.build_lo = 0xc003000du;
	phys_gp.ack = false;
	assert(session.SwitchPersona("coleco", false, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(active_desc.core.id == "fes.coleco" && active_desc.core.system == "coleco");
	assert(active_desc.abi.id == FesApplicationABIID && caps == 0x007eu);
	assert(De25Declares(active_desc, FesApplicationInterfaceMediaBlobStreamID));
	assert(De25Declares(active_desc, FesApplicationInterfaceKeypadPortsID));
	assert(!phys_gp.running);

	ops.expected_persona = b.specs[13].bytes;
	ops.loaded_hw_persona = b.specs[13].hardware_id;
	phys_gp.abi_tag = FesSimpleComputerAbiTag;
	phys_gp.abi_minor = 0;
	phys_gp.caps = FesSimpleComputerCapabilityKeyboard | FesSimpleComputerCapabilityVideoFixed720p60 |
		FesSimpleComputerCapabilityMediaBlob | FesSimpleComputerCapabilityMediaBlobStream |
		FesSimpleComputerCapabilityAudioPcmS16Stereo48k;
	phys_gp.build_lo = 0xc003000eu;
	phys_gp.ack = false;
	assert(session.SwitchPersona("sms", false, clk.NowMs() + 500, &caps, &active_desc, &caps32).ok());
	assert(active_desc.core.id == "fes.sms" && active_desc.core.system == "sms");
	assert(active_desc.abi.id == FesSimpleComputerABIID && caps == 0x001fu);
	assert(De25Declares(active_desc, FesSimpleComputerInterfaceKeyboardID));
	assert(De25Declares(active_desc, FesSimpleComputerInterfaceMediaBlobStreamID));
	assert(!phys_gp.running);

	// 5. StopToIdle clears ActiveDescriptor and returns idle.
	ops.expected_persona = b.specs[0].bytes;
	ops.loaded_hw_persona = b.specs[0].hardware_id;
	assert(session.StopToIdle(clk.NowMs() + 500).ok());
	assert(!session.ActiveDescriptor(&active_desc));
	assert(session.Shutdown(clk.NowMs() + 500).ok());

	// 6. Capture-capable personas auto-open HPS DDR window, synthesize required
	// scanout/capture/session-display interfaces across all 4 ABIs, preserve
	// session-display, and fail closed on invalid configurations.
	{
		BundleDir cb;
		cb.specs = {
			{"idle", "fes.menu", "persona_idle.rbf", 0xc0030001u, "idle-persona-bytes"},
			{"zx81", "fes.zx81", "persona_zx81.rbf", 0xc0030002u, "zx81-cap-bytes", "de25-native"},
			{"486sx", "fes.pc386", "persona_486sx.rbf", 0xc0030003u, "pc386-cap-bytes", "pc386-native"},
			{"coleco", "fes.coleco", "persona_coleco.rbf", 0xc003000du, "coleco-cap-bytes", "de25-native"},
			{"sms", "fes.sms", "persona_sms.rbf", 0xc003000eu, "sms-cap-bytes", "de25-native"},
			{"pong", "fes.pong", "persona_pong.rbf", 0xc0030004u, "pong-cap-bytes", "de25-native"},
			{"legacy", "fes.zx81", "persona_legacy.rbf", 0xc003000fu, "legacy-bytes"},
		};
		cb.Materialize();
		std::unique_ptr<De25HdmiPrShellBundle> cbundle;
		assert(OpenDe25HdmiPrShellBundle(cb.dir, &cbundle).ok());
		std::array<std::uint32_t, 4> cbuild_words{};
		assert(cbundle->ControlBuildWords(&cbuild_words).ok());

		mister_test::de25_pr::Endpoint cendpoint;
		SessionMmioOps cmmio_ops(cendpoint);
		SessionOps cops(paths, clk, cendpoint);
		cops.startup = &cmmio_ops;
		cops.expected_base = cb.shell_bytes;
		cops.expected_persona = cb.specs[0].bytes;
		cops.loaded_hw_persona = cb.specs[0].hardware_id;
		cops.control_build_id = cbundle->control_build_id;
		mister_test::de25_menu::Operations cmenu_ops;
		LinuxDe25Menu cmenu(clk, cmenu_ops);
		LinuxDe25FpgaManager cfpga(clk, lease, paths, cops, &cmenu);
		StubScanout cscanout;
		StubWindowOps cwin_ops(cendpoint, cbuild_words);
		De25HpsWindow cwin(cwin_ops);
		DiskWindow cdisk_win(cwin);
		PersonaMockBridge cphys_gp;
		De25PrBridgeMmio cbridge_gp(cphys_gp);
		FesGp cgp(cbridge_gp, clk, FesGpTransport::de25_pr_bridge);
		FesGpCoreDriver cdrv(cgp);
		De25HdmiPrShellSession csession(clk, cfpga, cscanout, &cwin, &cgp, &cdrv, &cdisk_win);

		assert(csession.Start(*cbundle, clk.NowMs() + 500).ok());

		CoreDescriptor desc;
		std::uint32_t ccaps32 = 0;
		std::uint16_t ccaps = 0;
		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr;
		cphys_gp.build_lo = cb.specs[1].hardware_id;
		cphys_gp.ack = false;
		assert(DiscoverDe25PrPersonaDescriptor(cgp, *cbundle->FindPersona("zx81"), false, clk.NowMs() + 500, &desc, &ccaps32).code ==
			ErrorCode::invalid_request);
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60;
		assert(DiscoverDe25PrPersonaDescriptor(cgp, *cbundle->FindPersona("zx81"), true, clk.NowMs() + 500, &desc, &ccaps32).code ==
			ErrorCode::invalid_request);

		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 1;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr;
		cphys_gp.build_lo = cb.specs[2].hardware_id;
		assert(DiscoverDe25PrPersonaDescriptor(cgp, *cbundle->FindPersona("486sx"), true, clk.NowMs() + 500, &desc, &ccaps32).code ==
			ErrorCode::invalid_request);

		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr |
			FesComputerCapabilityPc386Machine;
		assert(DiscoverDe25PrPersonaDescriptor(cgp, *cbundle->FindPersona("486sx"), true, clk.NowMs() + 500, &desc, &ccaps32).code ==
			ErrorCode::invalid_request);

		auto has_iface = [](const CoreDescriptor& d, const char* id, std::uint16_t major, std::uint16_t minor, bool req) {
			return std::any_of(d.interfaces.begin(), d.interfaces.end(), [&](const CoreInterface& item) {
				return item.id == id && item.major == major && item.minor == minor && item.required == req;
			});
		};

		// fes.computer 1.0 (zx81, de25-native) with stale PR dirty+frozen wake-up bits
		cops.expected_persona = cb.specs[1].bytes;
		cops.loaded_hw_persona = cb.specs[1].hardware_id;
		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr |
			FesComputerCapabilityMediaZx81Tape | FesComputerCapabilityMediaZx81TapeWrite;
		cphys_gp.build_lo = cb.specs[1].hardware_id;
		cphys_gp.snapshot_flags = FesComputerMediaSnapshotDirtyMask | FesComputerMediaSnapshotFrozenMask;
		cphys_gp.snapshot_resumed = false;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("zx81", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(cphys_gp.snapshot_resumed);
		assert((cphys_gp.snapshot_flags & FesComputerMediaSnapshotFrozenMask) == 0);
		assert(csession.Status().window_open && cwin.IsOpen());
		assert(has_iface(desc, kDe25HpsWindowInterfaceID, 1, 0, true));
		assert(has_iface(desc, FesComputerInterfaceMemoryHpsDdrID, 1, 0, true));
		assert(has_iface(desc, "fes.fabric.de25-scanout", 1, 3, true));
		assert(has_iface(desc, FesComputerInterfaceVideoSessionDisplayID, 1, 0, true));
		assert(has_iface(desc, "fes.capture.de25-native", 1, 0, false));

		// fes.computer 1.1 (486sx, pc386-native)
		cops.expected_persona = cb.specs[2].bytes;
		cops.loaded_hw_persona = cb.specs[2].hardware_id;
		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 1;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr |
			FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine;
		cphys_gp.build_lo = cb.specs[2].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("486sx", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(csession.Status().window_open && cwin.IsOpen());
		assert(has_iface(desc, "fes.capture.pc386-native", 1, 0, false));
		assert(has_iface(desc, FesComputerInterfaceVideoSessionDisplayID, 1, 0, true));

		// fes.application 1.0 (coleco, de25-native)
		cops.expected_persona = cb.specs[3].bytes;
		cops.loaded_hw_persona = cb.specs[3].hardware_id;
		cphys_gp.abi_tag = FesApplicationAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesApplicationCapabilityVideoFixed720p60 | FesApplicationCapabilityMemoryHpsDdr;
		cphys_gp.build_lo = cb.specs[3].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("coleco", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(csession.Status().window_open && cwin.IsOpen());
		assert(has_iface(desc, kDe25HpsWindowInterfaceID, 1, 0, true));
		assert(has_iface(desc, "fes.fabric.de25-scanout", 1, 3, true));
		assert(has_iface(desc, FesComputerInterfaceVideoSessionDisplayID, 1, 0, true));
		assert(has_iface(desc, "fes.capture.de25-native", 1, 0, false));

		// fes.simple-computer 1.0 (sms, de25-native)
		cops.expected_persona = cb.specs[4].bytes;
		cops.loaded_hw_persona = cb.specs[4].hardware_id;
		cphys_gp.abi_tag = FesSimpleComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesSimpleComputerCapabilityVideoFixed720p60 | FesSimpleComputerCapabilityMemoryHpsDdr;
		cphys_gp.build_lo = cb.specs[4].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("sms", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(csession.Status().window_open && cwin.IsOpen());
		assert(has_iface(desc, kDe25HpsWindowInterfaceID, 1, 0, true));
		assert(has_iface(desc, "fes.fabric.de25-scanout", 1, 3, true));
		assert(has_iface(desc, FesComputerInterfaceVideoSessionDisplayID, 1, 0, true));
		assert(has_iface(desc, "fes.capture.de25-native", 1, 0, false));

		// fes.simple-game 1.0 (pong, de25-native — synthesizes memory.hps-ddr)
		cops.expected_persona = cb.specs[5].bytes;
		cops.loaded_hw_persona = cb.specs[5].hardware_id;
		cphys_gp.abi_tag = FesGpAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesGpCapabilityGamepad | FesGpCapabilityVideoFixed720p60;
		cphys_gp.build_lo = cb.specs[5].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("pong", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(csession.Status().window_open && cwin.IsOpen());
		assert(has_iface(desc, FesComputerInterfaceMemoryHpsDdrID, 1, 0, true));
		assert(has_iface(desc, kDe25HpsWindowInterfaceID, 1, 0, true));
		assert(has_iface(desc, "fes.fabric.de25-scanout", 1, 3, true));
		assert(has_iface(desc, FesComputerInterfaceVideoSessionDisplayID, 1, 0, true));
		assert(has_iface(desc, "fes.capture.de25-native", 1, 0, false));

		// Legacy non-capture persona still strips session-display.
		cops.expected_persona = cb.specs[6].bytes;
		cops.loaded_hw_persona = cb.specs[6].hardware_id;
		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityVideoSessionDisplay;
		cphys_gp.build_lo = cb.specs[6].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("legacy", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		assert(!csession.Status().window_open && !cwin.IsOpen());
		assert(!De25Declares(desc, FesComputerInterfaceVideoSessionDisplayID));

		// A failed media retirement after Hold must keep the window mapped and
		// prevent the partial reconfiguration from discarding the old persona.
		cops.expected_persona = cb.specs[1].bytes;
		cops.loaded_hw_persona = cb.specs[1].hardware_id;
		cphys_gp.abi_tag = FesComputerAbiTag;
		cphys_gp.abi_minor = 0;
		cphys_gp.caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMemoryHpsDdr;
		cphys_gp.build_lo = cb.specs[1].hardware_id;
		cphys_gp.ack = false;
		assert(csession.SwitchPersona("zx81", false, clk.NowMs() + 500, &ccaps, &desc, &ccaps32).ok());
		const auto swaps_before_failed_save = csession.Status().hot_swap_count;
		const Error save_failed = csession.StopToIdle(clk.NowMs() + 500, [&] {
			assert(!cphys_gp.running && cwin.IsOpen());
			assert(cfpga.TwoTierStatus().slot_frozen);
			assert(cwin.WaitForQuiesce(clk, clk.NowMs() + 500).ok());
			return Error{ErrorCode::save_failed, "injected save failure", "media_data"};
		});
		assert(save_failed.code == ErrorCode::save_failed && csession.Status().poisoned);
		assert(cwin.IsOpen() && csession.Status().hot_swap_count == swaps_before_failed_save);
		assert(csession.Shutdown(clk.NowMs() + 500, [] { return Error{}; }).ok());
	}

	close(lease);
	std::string cmd = "rm -rf -- '" + root + "'";
	assert(!std::system(cmd.c_str()));
	std::cout << "De25HdmiPrShellSession persona driver bring-up & discovery pass\n";
}

void TransientUnderflowRecoveryTests()
{
	BundleDir b;
	b.Materialize();
	std::unique_ptr<De25HdmiPrShellBundle> bundle;
	assert(OpenDe25HdmiPrShellBundle(b.dir, &bundle).ok());
	std::array<std::uint32_t, 4> build_words{};
	assert(bundle->ControlBuildWords(&build_words).ok());

	const char* tmp = std::getenv("TMPDIR");
	std::string pattern = (tmp && *tmp ? tmp : "/tmp");
	pattern += "/fes-pr-rec-XXXXXX";
	std::vector<char> buf(pattern.begin(), pattern.end());
	buf.push_back('\0');
	const std::string root = mkdtemp(buf.data());
	De25FpgaTestPaths paths{
		root + "/config", root + "/firmware", root + "/state", root + "/search",
		root + "/lease", root + "/record", root + "/notes", root + "/lib-fw", {}
	};
	for (const auto& p : {paths.config, paths.config + "/device-tree", paths.config + "/device-tree/overlays",
		paths.firmware, paths.default_firmware})
		assert(!mkdir(p.c_str(), 0700));
	Put(paths.state, "unknown\n");
	Put(paths.search, "\n");
	Put(paths.notes, "test kernel notes");
	Put(paths.record,
		"{\"classification\":\"de25-owner-candidate\",\"kernel\":\"6.12.11-fes-de25-owner\","
		"\"programming_contract\":\"de25-hps-first-retained-v1\","
		"\"kernel_notes_sha256\":\"" + ShaHex("test kernel notes") + "\","
		"\"hdmi_pr_shell_contract\":\"de25-hdmi-pr-shell-v1\"}");
	assert(!chmod(paths.record.c_str(), 0644));
	int lease = open(paths.lease.c_str(), O_RDWR | O_CREAT | O_CLOEXEC, 0600);
	assert(lease >= 0 && !flock(lease, LOCK_EX | LOCK_NB));

	// 1. Stubbed session: verify recovery happens strictly AFTER window release
	//    and BEFORE PR swap/window open, on both SwitchPersona() and StopToIdle().
	{
		Time clk;
		mister_test::de25_pr::Endpoint endpoint;
		SessionMmioOps mmio_ops(endpoint);
		SessionOps ops(paths, clk, endpoint);
		ops.startup = &mmio_ops;
		ops.control_build_id = bundle->control_build_id;
		ops.expected_base = b.shell_bytes;
		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		mister_test::de25_menu::Operations menu_ops;
		LinuxDe25Menu menu(clk, menu_ops);
		LinuxDe25FpgaManager fpga(clk, lease, paths, ops, &menu);

		StubScanout scanout;
		StubWindowOps win_ops(endpoint, build_words);
		De25HpsWindow window(win_ops);
		MockBridgePhysMmio phys_gp;
		De25PrBridgeMmio bridge_gp(phys_gp);
		FesGp gp(bridge_gp, clk, FesGpTransport::de25_pr_bridge);
		De25HdmiPrShellSession session(clk, fpga, scanout, &window, &gp);

		assert(session.Start(*bundle, clk.NowMs() + 500).ok());
		// Switch idle -> 486sx with a window open.
		ops.expected_persona = b.specs[2].bytes;
		ops.loaded_hw_persona = b.specs[2].hardware_id;
		phys_gp.capabilities = 0x0013u;
		phys_gp.ack = false;
		assert(session.SwitchPersona("486sx", true, clk.NowMs() + 500).ok());
		assert(session.Status().window_open && window.IsOpen());

		// Trigger transient underflow recovery during window -> window switch.
		bool window_open_during_revoke = true;
		std::vector<std::string> events;
		scanout.needs_recovery = true;
		scanout.on_event = [&](const char* ev) {
			if (std::string(ev) == "scanout_revoke") window_open_during_revoke = window.IsOpen();
			events.emplace_back(ev);
		};
		ops.expected_persona = b.specs[2].bytes;
		ops.loaded_hw_persona = b.specs[2].hardware_id;
		phys_gp.ack = false;
		assert(session.SwitchPersona("486sx", true, clk.NowMs() + 500).ok());
		assert(!window_open_during_revoke);
		assert(session.Status().scanout_recovery_count == 1);
		assert(session.Status().scanout_active && !session.Status().poisoned);
		assert(scanout.revokes == 1 && scanout.binds == 2 && scanout.enables == 2);
		assert((events == std::vector<std::string>{
			"scanout_revoke", "scanout_bind", "scanout_activate", "scanout_configure", "scanout_enable"}));
		scanout.on_event = {};

		// Trigger recovery on StopToIdle() (window -> idle).
		scanout.needs_recovery = true;
		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		assert(session.StopToIdle(clk.NowMs() + 500).ok());
		assert(!window.IsOpen() && !session.Status().window_open);
		assert(session.Status().scanout_recovery_count == 2);
		assert(scanout.revokes == 2 && scanout.binds == 3 && scanout.enables == 3);
		assert(session.Shutdown(clk.NowMs() + 500).ok());
	}

	// 2. Failed recovery poisons session and clears scanout_active.
	{
		Time clk;
		mister_test::de25_pr::Endpoint endpoint;
		SessionMmioOps mmio_ops(endpoint);
		SessionOps ops(paths, clk, endpoint);
		ops.startup = &mmio_ops;
		ops.control_build_id = bundle->control_build_id;
		ops.expected_base = b.shell_bytes;
		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		mister_test::de25_menu::Operations menu_ops;
		LinuxDe25Menu menu(clk, menu_ops);
		LinuxDe25FpgaManager fpga(clk, lease, paths, ops, &menu);

		StubScanout scanout;
		MockBridgePhysMmio phys_gp;
		De25PrBridgeMmio bridge_gp(phys_gp);
		FesGp gp(bridge_gp, clk, FesGpTransport::de25_pr_bridge);
		De25HdmiPrShellSession session(clk, fpga, scanout, nullptr, &gp);

		assert(session.Start(*bundle, clk.NowMs() + 500).ok());
		scanout.needs_recovery = true;
		scanout.fail_recovery_revoke = true;
		assert(!session.SwitchPersona("zx81", false, clk.NowMs() + 500).ok());
		assert(session.Status().poisoned && !session.Status().scanout_active);
		assert(session.Status().scanout_recovery_count == 0);
		assert(!session.Shutdown(clk.NowMs() + 500).ok());
		scanout.fail_recovery_revoke = false;
		assert(session.Shutdown(clk.NowMs() + 500).ok());
	}

	// 3. Real LinuxDe25Menu + LinuxDe25MenuShellScanout integration:
	//    transient underflow (0x59/0x8/underflows=1) recovers cleanly;
	//    non-underflow response error (0x4) stays fail-closed without recovery.
	{
		Time clk;
		mister_test::de25_pr::Endpoint endpoint;
		SessionMmioOps mmio_ops(endpoint);
		SessionOps ops(paths, clk, endpoint);
		ops.startup = &mmio_ops;
		ops.control_build_id = bundle->control_build_id;
		ops.expected_base = b.shell_bytes;
		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		mister_test::de25_menu::Operations menu_ops;
		LinuxDe25Menu menu(clk, menu_ops);
		LinuxDe25FpgaManager fpga(clk, lease, paths, ops, &menu);

		struct BundleMenuOps final : De25MenuOperations {
			mister_test::de25_menu::Operations inner;
			std::array<std::uint32_t, 4> expected_build;
			explicit BundleMenuOps(std::array<std::uint32_t, 4> w) : expected_build(w) { inner.state.build_id = w; }
			Error OwnerAbi(std::uint32_t* o) override { return inner.OwnerAbi(o); }
			Error OwnerInfo(bool* p, De25MenuGrant* o) override { return inner.OwnerInfo(p, o); }
			Error Allocate(int* o) override { Error e = inner.Allocate(o); inner.state.build_id = expected_build; return e; }
			Error Info(int fd, De25MenuGrant* o) override { return inner.Info(fd, o); }
			Error Poll(int fd, De25MenuGrant* o) override { return inner.Poll(fd, o); }
			Error Publish(int fd, std::uint64_t g, std::uint32_t s, std::uint32_t slot) override { return inner.Publish(fd, g, s, slot); }
			Error RevokeGrant(int fd, bool* d) override { return inner.RevokeGrant(fd, d); }
			Error Reap(bool* d) override { return inner.Reap(d); }
			Error Idle(bool* i) override { return inner.Idle(i); }
			Error Duplicate(int fd, int* o) override { return inner.Duplicate(fd, o); }
			void Close(int fd) override { inner.Close(fd); }
			void WaitMs(std::uint32_t ms) override { inner.WaitMs(ms); }
		} bundle_menu_ops(build_words);

		LinuxDe25Menu real_menu(clk, bundle_menu_ops);
		LinuxDe25MenuShellScanout real_scanout(real_menu);
		MockBridgePhysMmio phys_gp;
		De25PrBridgeMmio bridge_gp(phys_gp);
		FesGp gp(bridge_gp, clk, FesGpTransport::de25_pr_bridge);
		De25HdmiPrShellSession session(clk, fpga, real_scanout, nullptr, &gp);

		assert(session.Start(*bundle, clk.NowMs() + 500).ok());
		assert(bundle_menu_ops.inner.allocations == 1 && bundle_menu_ops.inner.reaps == 0);

		// Inject transient underflow on Poll().
		bundle_menu_ops.inner.poll_error = true;
		bundle_menu_ops.inner.state.state = 2u | 4u;
		bundle_menu_ops.inner.state.hardware_status =
			FesDe25ScanoutStatusConfigured | FesDe25ScanoutStatusDrained |
			FesDe25ScanoutStatusFault | FesDe25ScanoutStatusDisplayReady;
		bundle_menu_ops.inner.state.hardware_errors = FesDe25ScanoutErrorUnderflow;
		bundle_menu_ops.inner.state.underflows = 1;
		bundle_menu_ops.inner.state.outstanding = 0;

		MenuDisplayInfo info;
		assert(!session.PollScanout(clk.NowMs() + 500, &info).ok());
		assert(real_scanout.NeedsRecovery());

		// SwitchPersona() cleanly reaps, re-allocates, re-configures, and clears fault.
		bundle_menu_ops.inner.poll_error = false;
		ops.expected_persona = b.specs[1].bytes;
		ops.loaded_hw_persona = b.specs[1].hardware_id;
		phys_gp.capabilities = 0x0001u;
		phys_gp.ack = false;
		assert(session.SwitchPersona("zx81", false, clk.NowMs() + 500).ok());
		assert(session.Status().scanout_recovery_count == 1);
		assert(bundle_menu_ops.inner.reaps == 1 && bundle_menu_ops.inner.allocations == 2);
		assert(!real_scanout.NeedsRecovery());
		assert(session.PollScanout(clk.NowMs() + 500, &info).ok());
		assert(!info.faulted && info.underflows == 0);

		// Inject non-underflow response error (0x4): must NOT recover.
		bundle_menu_ops.inner.poll_error = true;
		bundle_menu_ops.inner.state.state = 2u | 4u;
		bundle_menu_ops.inner.state.hardware_status =
			FesDe25ScanoutStatusConfigured | FesDe25ScanoutStatusDrained |
			FesDe25ScanoutStatusFault | FesDe25ScanoutStatusDisplayReady;
		bundle_menu_ops.inner.state.hardware_errors = FesDe25ScanoutErrorResponse;
		bundle_menu_ops.inner.state.underflows = 1;
		assert(!session.PollScanout(clk.NowMs() + 500, &info).ok());
		assert(!real_scanout.NeedsRecovery());

		ops.expected_persona = b.specs[0].bytes;
		ops.loaded_hw_persona = b.specs[0].hardware_id;
		assert(session.StopToIdle(clk.NowMs() + 500).ok());
		assert(session.Status().scanout_recovery_count == 1);
		assert(bundle_menu_ops.inner.reaps == 1 && bundle_menu_ops.inner.allocations == 2);
		assert(!session.PollScanout(clk.NowMs() + 500, &info).ok());

		assert(session.Shutdown(clk.NowMs() + 500).ok());
	}

	close(lease);
	std::string cmd = "rm -rf -- '" + root + "'";
	assert(!std::system(cmd.c_str()));
	std::cout << "De25HdmiPrShellSession transient underflow recovery tests pass\n";
}

} // namespace

int main()
{
	BundleValidationTests();
	BridgeMmioAndGpTests();
	SendBytesTests(FesGpTransport::de25_pr_bridge);
	SendBytesTests(FesGpTransport::de25_computer);
	SendBytesTests(FesGpTransport::de10_gp);
	MenuAudioTests();
	SessionLifecycleTests();
	TransientUnderflowRecoveryTests();
	PersonaDriverTests();
	std::cout << "de25_hdmi_pr_shell_test: passed\n";
	return 0;
}
