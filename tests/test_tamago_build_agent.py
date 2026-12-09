"""Tests for opt-in DE25-Nano fpgaload agentapi/mDNS/OTA build option validation."""
import argparse
import copy
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SHIPPED_FPGALOAD_PROFILE = ROOT / 'platform/embedded/nano/sd-profile.json'
VALID_UUID = 'aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee'
OPT_INS = [
    (False, 8080, VALID_UUID, False, True, 'FES-Nano', 'fes-nano.local', False, False),
    (False, 8080, VALID_UUID, True, False, '', '', False, False),
    (True, 8443, VALID_UUID, False, True, '', '', True, True),
    (True, 8080, '', True, False, '', '', False, True),
    (True, 8080, '', True, False, '', '', True, False),
]


def _load_build():
    path = ROOT / 'platform/embedded/tamago/build.py'
    spec = importlib.util.spec_from_file_location('fes_tamago_build_agent_test', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _admitted_network():
    return {'mac_index': 0, 'phy_address': 4, 'phy_id': 0x001cc916,
            'mac_address': '02:12:34:56:78:90', 'csr_clock_hz': 125000000,
            'rx_buffer_shift': 4, 'address': '192.0.2.2/24', 'gateway': '192.0.2.1',
            'dma_start': 0x9a000000, 'dma_size': 2 << 20, 'dma_identity': True,
            'rgmii_125mhz_ready': True}


class TamagoAgentBuildOptionTests(unittest.TestCase):
    def test_agent_runtime_options_validation(self):
        build = _load_build()
        net_profile = {'network': {'address': '192.0.2.2/24'}}
        no_net_profile = {'network': None}
        writable_plan = {'format': 1, 'scope': 'nano-owned-fat-storage-v1'}

        # Defaults stay disabled on any program/profile.
        self.assertEqual(
            build.agent_runtime_options('probe', no_net_profile, False, False, None),
            (0, '', False, False, '', '', False, False),
        )
        self.assertEqual(
            build.agent_runtime_options('fpgaload', no_net_profile, True, True, None, None, None, None, None, None, None, None, None),
            (0, '', False, False, '', '', False, False),
        )

        # Valid opt-in combinations.
        self.assertEqual(
            build.agent_runtime_options('fpgaload', net_profile, True, True, writable_plan, 8080, VALID_UUID, False, True, 'FES-Nano', 'fes-nano.local', True, True),
            (8080, VALID_UUID, False, True, 'FES-Nano', 'fes-nano.local', True, True),
        )
        self.assertEqual(
            build.agent_runtime_options('fpgaload', net_profile, True, True, None, 8081, '', True, False, '', '', False, False),
            (8081, '', True, False, '', '', False, False),
        )

        # Invalid gates/arguments fail closed.
        bad_cases = [
            ('probe', net_profile, True, True, None, 8080, '', True, False, '', '', False, False),
            ('fpgaload', net_profile, False, True, None, 8080, '', True, False, '', '', False, False),
            ('fpgaload', net_profile, True, False, None, 8080, '', True, False, '', '', False, False),
            ('fpgaload', no_net_profile, True, True, None, 8080, '', True, False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 0, VALID_UUID, False, True, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 65536, '', True, False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, True, '', True, False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, 'not-a-uuid', False, False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID.upper(), False, False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, '', False, True, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, False, 'FES-Nano', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, False, '', 'fes-nano.local', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, True, 'bad instance', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, True, 'a' * 64, '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, True, '', 'bad"host', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, True, '', 'a' * 254, False, False),
            ('fpgaload', net_profile, True, True, None, 8080, '', True, False, '', '', True, False),
            ('fpgaload', net_profile, True, True, None, 8080, '', True, False, '', '', False, True),
            ('fpgaload', net_profile, True, True, writable_plan, 0, '', False, False, '', '', False, True),
            ('fpgaload', net_profile, True, True, None, 8080, '', 'yes', False, '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, VALID_UUID, False, 'yes', '', '', False, False),
            ('fpgaload', net_profile, True, True, None, 8080, '', False, False, '', '', 'yes', False),
            ('fpgaload', net_profile, True, True, writable_plan, 8080, '', False, False, '', '', False, 'yes'),
        ]
        for args in bad_cases:
            with self.subTest(args=args):
                with self.assertRaises(ValueError):
                    build.agent_runtime_options(*args)

    def test_opt_in_is_dormant_on_shipped_fpgaload_profiles(self):
        build = _load_build()
        writable_plan = {'format': 1, 'scope': 'nano-owned-fat-storage-v1'}
        for profile_file in (
            SHIPPED_FPGALOAD_PROFILE,
            ROOT / 'platform/embedded/nano/sd-dma-profile.json',
        ):
            shipped = json.loads(profile_file.read_bytes())
            # Route 1: shipped SD profiles omit network, so every --agent-* opt-in fails as dormant.
            self.assertEqual(
                build.agent_runtime_options('fpgaload', shipped, True, True, None),
                (0, '', False, False, '', '', False, False),
            )
            for opt_in in OPT_INS:
                use_w, port, tid, allow_unauth, mdns, inst, host, ota, packages = opt_in
                plan = writable_plan if use_w else None
                with self.subTest(profile=profile_file.name, route='shipped', opt_in=opt_in):
                    with self.assertRaisesRegex(ValueError, 'dormant'):
                        build.agent_runtime_options('fpgaload', shipped, True, True, plan, port, tid, allow_unauth, mdns, inst, host, ota, packages)

            # Route 2: adding network alongside sd_control fails closed-bridge SD exclusion.
            with_network = copy.deepcopy(shipped)
            with_network['network'] = _admitted_network()
            with_network['handoff']['ethernet_platform_ready'] = True
            with self.subTest(profile=profile_file.name, route='sd exclusion'):
                with self.assertRaisesRegex(ValueError, 'closed-bridge SD ownership'):
                    build.profile_constants(with_network)

        # Route 3: clearing sd_control passes profile_constants and agent_runtime_options,
        # then fails build() before creating output (writable plan or source-derived SD profile).
        network_only = copy.deepcopy(json.loads(SHIPPED_FPGALOAD_PROFILE.read_bytes()))
        network_only['network'] = _admitted_network()
        network_only['handoff']['ethernet_platform_ready'] = True
        network_only['sd_control'] = None
        network_only['sd_input_clock_hz'] = 0
        self.assertIsNotNone(build.profile_constants(network_only)[5])

        with tempfile.TemporaryDirectory() as tmp:
            profile_path = Path(tmp) / 'network-profile.json'
            profile_path.write_text(json.dumps(network_only))
            output = Path(tmp) / 'never-built'
            for opt_in in OPT_INS:
                use_w, port, tid, allow_unauth, mdns, inst, host, ota, packages = opt_in
                if use_w:
                    continue
                args = argparse.Namespace(
                    interactive=False, disk=None, qemu=None, display=None,
                    program='fpgaload', profile=profile_path, package_id=None,
                    computer_control=True, computer_reload=True, computer_storage_return=True,
                    selected_programs=True, tenfoot_serial=True,
                    agent_port=port, agent_target_id=tid,
                    agent_allow_unauthenticated=allow_unauth, agent_mdns=mdns,
                    agent_instance=inst, agent_host=host, agent_ota=ota,
                    agent_packages=packages,
                    hps_first_project=Path(tmp), output=output,
                )
                with self.subTest(route='build pin', opt_in=opt_in):
                    with mock.patch.dict(os.environ, {'FES_EXPERIMENTAL_DE25_EMBEDDED': '1'}):
                        with self.assertRaisesRegex(ValueError, 'source-derived serial/SD profile'):
                            build.build(args)
                    self.assertFalse(output.exists())

    def test_appliance_writable_storage_option(self):
        build = _load_build()
        shipped = json.loads(SHIPPED_FPGALOAD_PROFILE.read_bytes())
        writable_plan = {'format': 1, 'scope': 'nano-owned-fat-storage-v1'}
        self.assertFalse(build.appliance_writable_storage_option('fpgaload', False, None, shipped, True, True))
        self.assertTrue(build.appliance_writable_storage_option('fpgaload', True, None, shipped, True, True))
        self.assertEqual(build.sd_transfer_clock_option('fpgaload', 50000000, None, {'appliance': True}), 50000000)

        for bad in (
            ('probe', True, None, shipped, True, True),
            ('fpgaload', True, writable_plan, shipped, True, True),
            ('fpgaload', True, None, shipped, False, True),
            ('fpgaload', True, None, shipped, True, False),
            ('fpgaload', True, None, {'sd_control': None}, True, True),
            ('fpgaload', 'yes', None, shipped, True, True),
        ):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                build.appliance_writable_storage_option(*bad)

    def test_de25_parity_and_controllable_agent_options(self):
        build = _load_build()
        menu = {'format': 1}
        self.assertFalse(build.de25_standard_option('fpgaload', False, menu, True, True, True, True, None))
        self.assertTrue(build.de25_standard_option('fpgaload', True, menu, True, True, True, True, None))
        for bad in (
            ('probe', True, menu, True, True, True, True, None),
            ('fpgaload', True, None, True, True, True, True, None),
            ('fpgaload', True, menu, False, True, True, True, None),
            ('fpgaload', True, menu, True, False, True, True, None),
            ('fpgaload', True, menu, True, True, False, True, None),
            ('fpgaload', True, menu, True, True, True, False, None),
            ('fpgaload', True, menu, True, True, True, True, {'id': 'spec48'}),
            ('fpgaload', 'yes', menu, True, True, True, True, None),
        ):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                build.de25_standard_option(*bad)

        self.assertFalse(build.agent_controllable_option('fpgaload', False, menu, True, True, True, False))
        self.assertTrue(build.agent_controllable_option('fpgaload', True, menu, True, True, True, False))
        for bad in (
            ('probe', True, menu, True, True, True, False),
            ('fpgaload', True, None, True, True, True, False),
            ('fpgaload', True, menu, False, True, True, False),
            ('fpgaload', True, menu, True, False, True, False),
            ('fpgaload', True, menu, True, True, False, False),
            ('fpgaload', True, menu, True, True, True, True),
            ('fpgaload', 'yes', menu, True, True, True, False),
        ):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                build.agent_controllable_option(*bad)

        self.assertEqual(build.hps_window_option('', ''), ('', ''))
        self.assertEqual(build.hps_window_option('0x90000000', '0x100000'), ('0x90000000', '0x100000'))
        for bad in (
            ('0x90000000', ''),
            ('', '0x100000'),
            ('0', '0x100000'),
            ('0x90000000', '0'),
            ('0x90000000', '0x20000001'),
            ('not-int', '0x1000'),
        ):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                build.hps_window_option(*bad)


if __name__ == '__main__':
    unittest.main()
