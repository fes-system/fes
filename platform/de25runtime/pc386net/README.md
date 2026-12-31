# pc386net

Pure-Go paravirtualized Ethernet frame ring (`fes.fabric.pc386-net`, v1.0) and
DOSBox-compatible IPX-over-UDP service for DE25 bare-metal FesOS (`tamago`).

It mirrors the Linux `libmister-runtime` `pc386_net` / `pc386_net_service`
implementation over the fixed 128 KiB HPS DDR window at `0x025A0000..0x025BFFFF`:

- `off`: disabled (no control-page ownership).
- `nat`: user-mode Ethernet + ARP + DHCP + IPv4 + ICMP + UDP/DNS + TCP NAT stack
  (`10.0.2.15/24`, gateway `10.0.2.2`, virtual DNS `10.0.2.3`).
- `ipx_client`: DOSBox IPXNET UDP client with automatic registration and
  Ethernet II / raw 802.3 / 802.2 LLC IPX translation.
- `ipx_server`: DOSBox IPXNET UDP hub (up to 16 peers, 120 s expiry) bridging
  remote peers and the local guest.
- `udp_l2`: raw L2 Ethernet frame tunnel over UDP.
