#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Prints a binary as 16 bit words in hex, eight to a line.
#   tohex.sh FILE.bin "comment"
echo "# $2"
od -An -v -tx1 -w16 "$1" | sed -E 's/ (..) (..)/ \1\2/g; s/^ //'
