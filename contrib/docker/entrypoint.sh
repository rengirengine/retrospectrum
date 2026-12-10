#!/bin/sh
# This script is the main process of the container. The script writes the
# starter configuration into the volume when the volume does not contain a
# configuration yet, as on the first run. Then it runs the daemon in the
# foreground with the script's own arguments, such as --metrics-address.

configuration="${RETROSPECTRUM_CONFIG:-$HOME/.config/retrospectrum/config}"
if [ ! -f "$configuration" ]; then
	retro config init
fi

retro start --foreground "$@" &
daemon=$!
# docker stop sends SIGTERM only to this script. The trap stops the daemon
# with retro stop. Otherwise, the daemon would be killed when the container
# stops, before it could record that it stopped.
trap 'retro stop' TERM INT
wait "$daemon"
status=$?
# The wait command returns with a status greater than 128 as soon as the
# trap for a signal has run. However, retro start may still be waiting for
# the daemon to stop. The script then waits a second time, until retro
# start exits.
if [ "$status" -gt 128 ]; then
	wait "$daemon"
	status=$?
fi
exit "$status"
