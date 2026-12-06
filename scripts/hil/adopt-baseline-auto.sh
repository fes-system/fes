#!/usr/bin/env bash
# Quiesce scheduled starts for a reviewed poller cutover; never stop a service.
set -eu
if [ "$#" -ne 2 ]; then
    echo "usage: $0 REVIEWED_SOURCE_SHA256 REVIEWED_INSTALLED_SHA256" >&2
    exit 2
fi
fes_source_hash=$1
fes_installed_hash=$2
fes_timer_regular=lander-baseline-promote.timer
fes_timer_nightly=lander-baseline-nightly.timer
fes_script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
fes_operator_home=$(getent passwd "$(id -u)" | cut -d: -f6)
case "$fes_operator_home" in
    /*) ;;
    *) echo "cannot find the operator's canonical home directory" >&2; exit 1 ;;
esac
fes_adoption_lock="$fes_operator_home/fes-hil/hilq-state/baseline-auto-adopt.lock"
umask 077
exec 9>>"$fes_adoption_lock"
if ! flock -n 9; then
    echo "another baseline poller adoption is active" >&2
    exit 1
fi

fes_timer_state() {
    timeout 15s systemctl --user show "$1" --property=ActiveState --value
}
fes_prior_regular=$(fes_timer_state "$fes_timer_regular")
fes_prior_nightly=$(fes_timer_state "$fes_timer_nightly")
for fes_prior in "$fes_prior_regular" "$fes_prior_nightly"; do
    case "$fes_prior" in
        active|inactive) ;;
        *) echo "timer state is neither active nor inactive: $fes_prior" >&2; exit 1 ;;
    esac
done

fes_restore_timers() {
    fes_status=$?
    trap - EXIT INT TERM
    if [ "$fes_prior_regular" = active ]; then
        timeout 15s systemctl --user start "$fes_timer_regular" || {
            echo "FAILED to restore $fes_timer_regular" >&2; fes_status=1;
        }
    fi
    if [ "$fes_prior_nightly" = active ]; then
        timeout 15s systemctl --user start "$fes_timer_nightly" || {
            echo "FAILED to restore $fes_timer_nightly" >&2; fes_status=1;
        }
    fi
    exit "$fes_status"
}
trap fes_restore_timers EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [ "$fes_prior_regular" = active ]; then
    timeout 15s systemctl --user stop "$fes_timer_regular"
fi
if [ "$fes_prior_nightly" = active ]; then
    timeout 15s systemctl --user stop "$fes_timer_nightly"
fi
# The installer fails immediately if any service or timer is running or has a
# pending job. It never waits for, stops, or kills an active promotion.
timeout 60s python3 "$fes_script_dir/install-baseline-auto.py" \
    --expected-source-sha256 "$fes_source_hash" \
    --expected-installed-sha256 "$fes_installed_hash"
timeout 60s python3 "$fes_script_dir/install-baseline-auto.py" \
    --expected-source-sha256 "$fes_source_hash" \
    --expected-installed-sha256 "$fes_installed_hash" --apply
