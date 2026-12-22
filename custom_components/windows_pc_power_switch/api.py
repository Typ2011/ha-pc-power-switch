"""Requests to the PC Power Switch program."""

from collections.abc import Iterable, Mapping
import re
import socket
from typing import Any

from aiohttp import (
    ClientConnectorError,
    ClientError,
    ClientOSError,
    ClientResponse,
    ClientTimeout,
    ConnectionTimeoutError,
    ServerDisconnectedError,
)

from homeassistant.const import CONF_API_KEY, CONF_HOST, CONF_PORT
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.device_registry import format_mac

from .const import DOMAIN

TIMEOUT = ClientTimeout(total=5)
# The PC waits up to 60 seconds for the user.
PAIR_TIMEOUT = ClientTimeout(total=70, sock_connect=5)
PAIR_REFUSALS = {
    403: "denied",
    409: "already_paired",
    429: "busy",
    503: "nobody_signed_in",
}


class InvalidAuth(HomeAssistantError):
    """The PC rejected the key."""


class UnexpectedResponse(HomeAssistantError):
    """The PC answered, but not as expected."""


class PairingRefused(HomeAssistantError):
    """The PC did not accept the pairing."""

    def __init__(self, reason: str) -> None:
        """Initialize the error."""
        super().__init__(reason)
        self.reason = reason


def parse_mac(value: Any) -> str | None:
    """Return the formatted MAC address, or None if it is not valid."""
    if not isinstance(value, str):
        return None
    mac = format_mac(value)
    return mac if re.fullmatch(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}", mac) else None


def _request(hass: HomeAssistant, config: Mapping[str, Any], method: str, path: str):
    return async_get_clientsession(hass).request(
        method,
        f"http://{config[CONF_HOST]}:{config[CONF_PORT]}{path}",
        headers={"Authorization": f"Bearer {config[CONF_API_KEY]}"},
        timeout=TIMEOUT,
    )


def _check_status(actual: int, expected: int) -> None:
    if actual == 401:
        raise InvalidAuth("The PC rejected the key")
    if actual != expected:
        raise UnexpectedResponse(
            f"The PC answered with unexpected HTTP status {actual}"
        )


async def _read_answer(response: ClientResponse) -> dict[str, Any]:
    try:
        answer = await response.json(content_type=None)
    except ValueError as err:
        raise UnexpectedResponse("The PC did not answer with valid JSON") from err
    if not isinstance(answer, dict) or answer.get("app") != DOMAIN:
        raise UnexpectedResponse("The answer is not from the PC Power Switch program")
    return answer


async def async_get_status(
    hass: HomeAssistant, config: Mapping[str, Any]
) -> dict[str, Any]:
    """Return the status of the PC."""
    async with _request(hass, config, "GET", "/status") as response:
        _check_status(response.status, 200)
        return await _read_answer(response)


async def async_pair(
    hass: HomeAssistant, host: str, port: int, code: str
) -> dict[str, Any]:
    """Ask the user of the PC for permission and return the PC's data and key."""
    async with async_get_clientsession(hass).post(
        f"http://{host}:{port}/pair", json={"code": code}, timeout=PAIR_TIMEOUT
    ) as response:
        if response.status in PAIR_REFUSALS:
            raise PairingRefused(PAIR_REFUSALS[response.status])
        _check_status(response.status, 200)
        answer = await _read_answer(response)
    if not all(
        isinstance(answer.get(field), str) and answer[field]
        for field in ("hostname", "key")
    ):
        raise UnexpectedResponse("The PC did not send its name and key")
    return answer


async def async_unpair(hass: HomeAssistant, config: Mapping[str, Any]) -> None:
    """Put the PC back into pairing mode."""
    async with _request(hass, config, "POST", "/unpair") as response:
        _check_status(response.status, 204)


async def async_shutdown(hass: HomeAssistant, config: Mapping[str, Any]) -> None:
    """Shut the PC down."""
    try:
        async with _request(hass, config, "POST", "/shutdown") as response:
            _check_status(response.status, 202)
    except (ClientConnectorError, ConnectionTimeoutError) as err:
        raise HomeAssistantError("Shutdown failed: the PC is not reachable") from err
    except ServerDisconnectedError, ClientOSError, TimeoutError:
        # Request was probably sent and the PC went down before answering.
        # If not, polling shows the PC as on again once the hold expires.
        pass
    except ClientError as err:
        raise HomeAssistantError(f"Shutdown failed: {err}") from err


def send_magic_packet(mac: str, addresses: Iterable[str]) -> None:
    """Send a Wake-on-LAN packet to the broadcast addresses."""
    packet = b"\xff" * 6 + bytes.fromhex(mac.replace(":", "")) * 16
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        sent = False
        for address in addresses:
            try:
                sock.sendto(packet, (address, 9))
                sent = True
            except OSError as err:
                error = err
        if not sent:
            raise error
