"""Search for PCs in pairing mode."""

import asyncio
import json
from typing import Any, NamedTuple, override

from homeassistant.components import network
from homeassistant.core import HomeAssistant

from .api import parse_mac
from .const import DEFAULT_PORT, DOMAIN

MESSAGE = b"pc-power-switch-discover-v1"
SECONDS = 2


class DiscoveredPc(NamedTuple):
    """A PC that waits to be paired."""

    hostname: str
    host: str
    port: int


class _Protocol(asyncio.DatagramProtocol):
    def __init__(self) -> None:
        self.found: dict[str, DiscoveredPc] = {}

    @override
    def datagram_received(self, data: bytes, addr: tuple[str | Any, int]) -> None:
        try:
            reply = json.loads(data)
        except ValueError, RecursionError:
            return
        if not isinstance(reply, dict) or reply.get("app") != DOMAIN:
            return
        mac = parse_mac(reply.get("mac"))
        hostname = reply.get("hostname")
        port = reply.get("port")
        if mac and isinstance(hostname, str) and type(port) is int and 0 < port < 65536:
            self.found.setdefault(mac, DiscoveredPc(hostname, addr[0], port))


async def async_discover(hass: HomeAssistant) -> dict[str, DiscoveredPc]:
    """Return the PCs in pairing mode by MAC address."""
    addresses = await network.async_get_ipv4_broadcast_addresses(hass)
    try:
        transport, protocol = await hass.loop.create_datagram_endpoint(
            _Protocol, local_addr=("0.0.0.0", 0), allow_broadcast=True
        )
    except OSError:
        return {}
    try:
        for address in addresses:
            transport.sendto(MESSAGE, (str(address), DEFAULT_PORT))
        await asyncio.sleep(SECONDS)
    finally:
        transport.close()
    return protocol.found
