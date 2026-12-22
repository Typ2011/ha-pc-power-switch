"""Tests for the PC Power Switch integration. All network access is mocked."""

import asyncio
from contextlib import nullcontext
from datetime import timedelta
from ipaddress import IPv4Address
import json
import socket
from unittest.mock import patch

from aiohttp import (
    ClientConnectionError,
    ClientConnectorError,
    ClientOSError,
    ConnectionTimeoutError,
    ServerDisconnectedError,
    web,
)
import pytest
from pytest_homeassistant_custom_component.common import (
    MockConfigEntry,
    async_fire_time_changed,
)

from custom_components.windows_pc_power_switch.const import DOMAIN
from custom_components.windows_pc_power_switch.discovery import DiscoveredPc, async_discover
from homeassistant.config_entries import SOURCE_USER, ConfigEntryState
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import device_registry as dr

URL = "http://pc.test:9770"
MAC = "aa:bb:cc:dd:ee:ff"
STATUS = {"app": DOMAIN, "version": "1.0.0", "hostname": "MyPC", "mac": MAC}
CONNECTION = {"host": "pc.test", "port": 9770, "api_key": "secret-key"}
PAIRED = {**STATUS, "key": "secret-key"}
OTHER_MAC = "11:22:33:44:55:66"
FOUND = {MAC: DiscoveredPc("MyPC", "pc.test", 9770)}
ENTITY = "switch.mypc"
DISCOVERY = "custom_components.windows_pc_power_switch.discovery"
BROADCAST = "homeassistant.components.network.async_get_ipv4_broadcast_addresses"
SOCKET = "custom_components.windows_pc_power_switch.api.socket.socket"


def mock_pc(aioclient_mock, **status):
    """Replace all mocked responses with a new /status response."""
    aioclient_mock.clear_requests()
    aioclient_mock.get(f"{URL}/status", **(status or {"json": STATUS}))


def mock_pc_off(aioclient_mock):
    mock_pc(aioclient_mock, exc=ClientConnectionError())


async def setup_entry(hass):
    entry = MockConfigEntry(
        domain=DOMAIN, title="MyPC", unique_id=MAC, data={**CONNECTION, "mac": MAC}
    )
    entry.add_to_hass(hass)
    await hass.config_entries.async_setup(entry.entry_id)
    await hass.async_block_till_done()
    return entry


async def advance(hass, freezer, seconds):
    freezer.tick(timedelta(seconds=seconds))
    async_fire_time_changed(hass)
    await hass.async_block_till_done(wait_background_tasks=True)


async def turn(hass, state):
    with patch("custom_components.windows_pc_power_switch.switch.send_magic_packet"):
        await hass.services.async_call(
            "switch", f"turn_{state}", {"entity_id": ENTITY}, blocking=True
        )


def state(hass):
    return hass.states.get(ENTITY).state


async def start_flow(hass, found):
    with patch(
        "custom_components.windows_pc_power_switch.config_flow.async_discover", return_value=found
    ):
        return await hass.config_entries.flow.async_init(
            DOMAIN, context={"source": SOURCE_USER}
        )


async def configure(hass, result, user_input=None):
    return await hass.config_entries.flow.async_configure(result["flow_id"], user_input)


async def pair_found_pc(hass):
    """Select the only PC and return the progress step."""
    result = await start_flow(hass, FOUND)
    result = await configure(hass, result, {"pc": MAC})
    assert result["type"] is FlowResultType.SHOW_PROGRESS
    return result


def finished_flow_entry(hass):
    [entry] = hass.config_entries.async_entries(DOMAIN)
    return entry


async def test_flow_select_pc(hass, aioclient_mock):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/pair", json={**PAIRED, "mac": "AA-BB-CC-DD-EE-FF"})
    found = {OTHER_MAC: DiscoveredPc("Other", "192.0.2.9", 9770), **FOUND}
    result = await start_flow(hass, found)
    assert result["step_id"] == "user"
    options = result["data_schema"].schema["pc"].config["options"]
    assert [option["label"] for option in options][:2] == [
        "Other (192.0.2.9)",
        "MyPC (pc.test)",
    ]
    assert options[2]["value"] == "manual"

    with patch("secrets.randbelow", return_value=7):
        result = await configure(hass, result, {"pc": MAC})
    assert result["type"] is FlowResultType.SHOW_PROGRESS
    assert result["description_placeholders"] == {"code": "0007"}
    await hass.async_block_till_done()
    # The key must not be used before the entry can be created.
    assert aioclient_mock.call_count == 1
    result = await configure(hass, result)
    assert result["type"] is FlowResultType.CREATE_ENTRY

    pair, status = aioclient_mock.mock_calls[:2]
    assert (str(pair[1]), pair[2]) == (f"{URL}/pair", {"code": "0007"})
    assert "Authorization" not in (pair[3] or {})
    assert str(status[1]) == f"{URL}/status"
    assert status[3]["Authorization"] == "Bearer secret-key"
    entry = finished_flow_entry(hass)
    assert entry.title == "MyPC"
    assert entry.unique_id == MAC
    assert entry.data == {**CONNECTION, "mac": MAC}
    assert not hass.config_entries.flow.async_progress()


async def test_flow_none_found_then_search_again(hass):
    result = await start_flow(hass, {})
    assert result["type"] is FlowResultType.MENU
    assert result["menu_options"] == ["user", "manual"]
    with patch(
        "custom_components.windows_pc_power_switch.config_flow.async_discover", return_value=FOUND
    ):
        result = await configure(hass, result, {"next_step_id": "user"})
    assert result["type"] is FlowResultType.FORM
    assert result["step_id"] == "user"


@pytest.mark.parametrize(
    ("found", "choice"),
    [({}, {"next_step_id": "manual"}), (FOUND, {"pc": "manual"})],
)
async def test_flow_manual(hass, aioclient_mock, found, choice):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/pair", json=PAIRED)
    result = await start_flow(hass, found)
    result = await configure(hass, result, choice)
    assert result["step_id"] == "manual"
    assert set(result["data_schema"].schema) == {"host", "port"}
    result = await configure(hass, result, {"host": "pc.test"})
    assert result["type"] is FlowResultType.SHOW_PROGRESS
    await hass.async_block_till_done()
    await configure(hass, result)
    assert finished_flow_entry(hass).data == {**CONNECTION, "mac": MAC}


async def test_flow_manual_invalid_address(hass, socket_enabled):
    """The address fails without network access, so the task ends immediately."""
    result = await start_flow(hass, {})
    result = await configure(hass, result, {"next_step_id": "manual"})
    result = await configure(hass, result, {"host": "a:b", "port": 9770})
    assert result["type"] is FlowResultType.SHOW_PROGRESS
    await hass.async_block_till_done()
    result = await configure(hass, result)
    assert result["errors"] == {"base": "cannot_connect"}


@pytest.mark.parametrize(
    ("pair", "status", "error"),
    [
        ({"status": 403}, {}, "denied"),
        ({"status": 409}, {}, "already_paired"),
        ({"status": 429}, {}, "busy"),
        ({"status": 503}, {}, "nobody_signed_in"),
        ({"status": 500}, {}, "unexpected"),
        ({"status": 401}, {}, "unexpected"),
        ({"text": "<html>"}, {}, "unexpected"),
        ({"json": STATUS}, {}, "unexpected"),  # no key
        ({"json": {**PAIRED, "mac": ""}}, {}, "no_mac"),
        ({"json": {**PAIRED, "mac": "garbage"}}, {}, "no_mac"),
        ({"exc": ClientConnectionError()}, {}, "cannot_connect"),
        ({"exc": TimeoutError()}, {}, "cannot_connect"),
        ({"json": PAIRED}, {"status": 401}, "unexpected"),
        ({"json": PAIRED}, {"exc": ClientConnectionError()}, "cannot_connect"),
    ],
)
async def test_flow_failure_then_retry(hass, aioclient_mock, pair, status, error):
    mock_pc(aioclient_mock, **status)
    aioclient_mock.post(f"{URL}/pair", **pair)
    with patch("secrets.randbelow", side_effect=[1111, 2222]):
        result = await pair_found_pc(hass)
        await hass.async_block_till_done()
        assert not hass.config_entries.async_entries(DOMAIN)
        result = await configure(hass, result)
        assert result["type"] is FlowResultType.FORM
        assert result["step_id"] == "failed"
        assert result["errors"] == {"base": error}

        mock_pc(aioclient_mock)
        aioclient_mock.post(f"{URL}/pair", json=PAIRED)
        result = await configure(hass, result, {})
    assert result["type"] is FlowResultType.SHOW_PROGRESS
    assert result["description_placeholders"] == {"code": "2222"}
    await hass.async_block_till_done()
    assert aioclient_mock.mock_calls[0][2] == {"code": "2222"}
    await configure(hass, result)
    assert finished_flow_entry(hass).data["api_key"] == "secret-key"


async def test_flow_updates_existing_entry(hass, aioclient_mock):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/pair", json=PAIRED)
    old = {"host": "old.test", "port": 1234, "api_key": "old-key", "mac": MAC}
    aioclient_mock.get("http://old.test:1234/status", exc=ClientConnectionError())
    entry = MockConfigEntry(domain=DOMAIN, title="MyPC", unique_id=MAC, data=old)
    entry.add_to_hass(hass)
    await hass.config_entries.async_setup(entry.entry_id)
    await hass.async_block_till_done()
    assert state(hass) == "off"

    result = await pair_found_pc(hass)
    await hass.async_block_till_done()
    result = await configure(hass, result)
    assert result["type"] is FlowResultType.ABORT
    assert result["reason"] == "connection_updated"
    await hass.async_block_till_done()
    assert finished_flow_entry(hass) is entry
    assert entry.data == {**CONNECTION, "mac": MAC}
    assert state(hass) == "on"  # reloaded with the new address


async def test_flow_closed_while_pairing(hass, aioclient_mock):
    cancelled = asyncio.Event()

    async def wait_for_user(method, url, data):
        try:
            await asyncio.Event().wait()
        except asyncio.CancelledError:
            cancelled.set()
            raise

    aioclient_mock.post(f"{URL}/pair", side_effect=wait_for_user)
    result = await pair_found_pc(hass)
    await asyncio.sleep(0)
    assert not cancelled.is_set()
    hass.config_entries.flow.async_abort(result["flow_id"])
    await hass.async_block_till_done()
    assert cancelled.is_set()
    assert not hass.config_entries.async_entries(DOMAIN)


@pytest.fixture
async def pc_socket(hass, socket_enabled):
    """A UDP server on loopback in place of PCs, returning the prepared replies."""
    requests, replies = [], []

    class Server(asyncio.DatagramProtocol):
        def connection_made(self, transport):
            self.transport = transport

        def datagram_received(self, data, addr):
            requests.append(data)
            for reply in replies:
                self.transport.sendto(reply, addr)

    transport, _ = await hass.loop.create_datagram_endpoint(
        Server, local_addr=("127.0.0.1", 0)
    )
    with (
        patch(BROADCAST, return_value={IPv4Address("127.0.0.1")}),
        patch(f"{DISCOVERY}.DEFAULT_PORT", transport.get_extra_info("sockname")[1]),
        patch(f"{DISCOVERY}.SECONDS", 0.3),
    ):
        yield requests, replies
    transport.close()


async def test_discovery(hass, pc_socket):
    requests, replies = pc_socket
    good = {**STATUS, "port": 9770}
    replies += [
        b"",
        b"\xff\xfe",
        b"not json",
        b"[" * 60000,
        b"[]",
        *(
            json.dumps({**good, "mac": f"00:00:00:00:00:0{index}", **bad}).encode()
            for index, bad in enumerate(
                [
                    {"app": "other"},
                    {"mac": ""},
                    {"mac": "garbage"},
                    {"mac": 5},
                    {"port": 0},
                    {"port": 65536},
                    {"port": "9770"},
                    {"port": True},
                    {"hostname": None},
                ]
            )
        ),
        json.dumps(good).encode(),
        json.dumps({**good, "mac": MAC.upper(), "hostname": "Again"}).encode(),
        json.dumps({**good, "mac": OTHER_MAC, "hostname": "Other"}).encode(),
    ]
    assert await async_discover(hass) == {
        MAC: DiscoveredPc("MyPC", "127.0.0.1", 9770),
        OTHER_MAC: DiscoveredPc("Other", "127.0.0.1", 9770),
    }
    assert requests == [b"pc-power-switch-discover-v1"]


async def test_discovery_without_replies(hass, pc_socket):
    assert await async_discover(hass) == {}


async def test_discovery_socket_error(hass):
    with (
        patch(BROADCAST, return_value={IPv4Address("127.0.0.1")}),
        patch.object(hass.loop, "create_datagram_endpoint", side_effect=OSError),
    ):
        assert await async_discover(hass) == {}


async def test_remove_unpairs(hass, aioclient_mock, caplog):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/unpair", status=204)
    entry = await setup_entry(hass)
    await hass.config_entries.async_remove(entry.entry_id)
    method, url, _, headers = aioclient_mock.mock_calls[-1]
    assert (method.upper(), str(url)) == ("POST", f"{URL}/unpair")
    assert headers["Authorization"] == "Bearer secret-key"
    assert "Could not unpair" not in caplog.text


@pytest.mark.parametrize(
    "unpair",
    [
        {"exc": ClientConnectionError()},
        {"exc": TimeoutError()},
        {"status": 401},
        {"status": 404},
    ],
)
async def test_remove_when_unpair_fails(hass, aioclient_mock, caplog, unpair):
    mock_pc_off(aioclient_mock)
    aioclient_mock.post(f"{URL}/unpair", **unpair)
    entry = await setup_entry(hass)
    await hass.config_entries.async_remove(entry.entry_id)
    assert not hass.config_entries.async_entries(DOMAIN)
    assert "Could not unpair MyPC" in caplog.text
    assert "choose to pair again" in caplog.text
    assert "secret-key" not in caplog.text


@pytest.mark.parametrize("exc", [ClientConnectionError(), TimeoutError()])
async def test_setup_with_pc_off_then_polling(hass, aioclient_mock, freezer, exc):
    mock_pc(aioclient_mock, exc=exc)
    entry = await setup_entry(hass)
    assert entry.state is ConfigEntryState.LOADED
    assert state(hass) == "off"
    [device] = dr.async_entries_for_config_entry(dr.async_get(hass), entry.entry_id)
    assert device.name == "MyPC"

    mock_pc(aioclient_mock)
    await advance(hass, freezer, 11)
    assert state(hass) == "on"

    assert await hass.config_entries.async_unload(entry.entry_id)


async def test_turn_on_sends_magic_packet(hass, aioclient_mock):
    mock_pc_off(aioclient_mock)
    await setup_entry(hass)
    addresses = {IPv4Address("192.0.2.255"), IPv4Address("255.255.255.255")}
    with patch(BROADCAST, return_value=addresses), patch(SOCKET) as sock_class:
        await hass.services.async_call(
            "switch", "turn_on", {"entity_id": ENTITY}, blocking=True
        )
    sock = sock_class.return_value.__enter__.return_value
    sock_class.assert_called_once_with(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setsockopt.assert_called_once_with(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
    packet = b"\xff" * 6 + b"\xaa\xbb\xcc\xdd\xee\xff" * 16
    assert sock.sendto.call_count == 2
    sock.sendto.assert_any_call(packet, ("192.0.2.255", 9))
    sock.sendto.assert_any_call(packet, ("255.255.255.255", 9))
    assert state(hass) == "on"


@pytest.mark.parametrize(
    ("results", "expected"),
    [([OSError("no route"), None], "on"), ([OSError] * 2, "off")],
)
async def test_turn_on_with_failing_adapters(hass, aioclient_mock, results, expected):
    mock_pc_off(aioclient_mock)
    await setup_entry(hass)
    addresses = {IPv4Address("192.0.2.255"), IPv4Address("255.255.255.255")}
    with patch(BROADCAST, return_value=addresses), patch(SOCKET) as sock_class:
        sock_class.return_value.__enter__.return_value.sendto.side_effect = results
        # Without this, a mocked context manager would swallow the exception.
        sock_class.return_value.__exit__.return_value = False
        with nullcontext() if expected == "on" else pytest.raises(HomeAssistantError):
            await hass.services.async_call(
                "switch", "turn_on", {"entity_id": ENTITY}, blocking=True
            )
    assert state(hass) == expected


async def test_turn_on_failure(hass, aioclient_mock):
    mock_pc_off(aioclient_mock)
    await setup_entry(hass)
    with (
        patch(SOCKET, side_effect=OSError("no network")),
        pytest.raises(HomeAssistantError, match="no network"),
    ):
        await hass.services.async_call(
            "switch", "turn_on", {"entity_id": ENTITY}, blocking=True
        )
    assert state(hass) == "off"


async def test_turn_off_holds_until_confirmed(hass, aioclient_mock, freezer):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/shutdown", status=202)
    await setup_entry(hass)
    await turn(hass, "off")
    method, url, _, headers = aioclient_mock.mock_calls[-1]
    assert (method.upper(), str(url)) == ("POST", f"{URL}/shutdown")
    assert headers["Authorization"] == "Bearer secret-key"
    assert state(hass) == "off"

    await advance(hass, freezer, 11)  # still on, must not flip
    assert state(hass) == "off"

    mock_pc_off(aioclient_mock)
    await advance(hass, freezer, 11)  # confirmed, hold is over
    assert state(hass) == "off"

    mock_pc(aioclient_mock)
    await advance(hass, freezer, 11)
    assert state(hass) == "on"


async def test_hold_expires(hass, aioclient_mock, freezer):
    mock_pc_off(aioclient_mock)
    await setup_entry(hass)
    await turn(hass, "on")
    for _ in range(11):
        await advance(hass, freezer, 10)
        assert state(hass) == "on"
    await advance(hass, freezer, 11)
    assert state(hass) == "off"


async def test_opposite_toggle_restarts_hold(hass, aioclient_mock, freezer):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/shutdown", status=202)
    await setup_entry(hass)
    await turn(hass, "off")
    await advance(hass, freezer, 100)
    assert state(hass) == "off"

    mock_pc(aioclient_mock, exc=ClientConnectionError())
    await turn(hass, "on")
    await advance(hass, freezer, 100)  # past the end of the first hold
    assert state(hass) == "on"
    await advance(hass, freezer, 21)
    assert state(hass) == "off"


@pytest.mark.parametrize(
    "shutdown",
    [
        {"status": 500},
        {"status": 401},
        {"exc": ClientConnectorError(None, OSError("refused"))},
        {"exc": ConnectionTimeoutError()},
    ],
)
async def test_failed_shutdown(hass, aioclient_mock, caplog, shutdown):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/shutdown", **shutdown)
    await setup_entry(hass)
    with pytest.raises(HomeAssistantError):
        await turn(hass, "off")
    assert state(hass) == "on"
    assert "secret-key" not in caplog.text


@pytest.mark.parametrize(
    "exc", [ServerDisconnectedError(), ClientOSError(), TimeoutError()]
)
async def test_connection_lost_after_shutdown_request(hass, aioclient_mock, exc):
    mock_pc(aioclient_mock)
    aioclient_mock.post(f"{URL}/shutdown", exc=exc)
    await setup_entry(hass)
    await turn(hass, "off")
    assert state(hass) == "off"


async def test_401_while_running(hass, aioclient_mock, freezer, caplog):
    mock_pc(aioclient_mock)
    await setup_entry(hass)
    mock_pc(aioclient_mock, status=401)
    await advance(hass, freezer, 11)
    assert state(hass) == "unavailable"
    assert "PC is on but misconfigured: The PC rejected the key" in caplog.text
    mock_pc(aioclient_mock)
    await advance(hass, freezer, 11)
    assert state(hass) == "on"


async def test_401_during_setup_is_retried(hass, aioclient_mock, freezer):
    mock_pc(aioclient_mock, status=401)
    entry = await setup_entry(hass)
    assert entry.state is ConfigEntryState.SETUP_RETRY
    mock_pc(aioclient_mock)
    await advance(hass, freezer, 30)
    assert entry.state is ConfigEntryState.LOADED
    assert state(hass) == "on"


async def test_real_connection_drop_is_accepted(hass, socket_enabled):
    """A local server that closes without answering, to check aiohttp's real errors."""
    from custom_components.windows_pc_power_switch.api import async_shutdown

    async def drop(reader, writer):
        await reader.readuntil(b"\r\n\r\n")
        writer.close()

    server = await asyncio.start_server(drop, "127.0.0.1", 0)
    config = {
        **CONNECTION,
        "host": "127.0.0.1",
        "port": server.sockets[0].getsockname()[1],
    }
    await async_shutdown(hass, config)
    server.close()
    await server.wait_closed()
    with pytest.raises(HomeAssistantError, match="not reachable"):
        await async_shutdown(hass, config)


async def test_pair_and_remove_over_real_http(hass, socket_enabled):
    """A local server in place of the PC, to check what is really sent."""
    calls = []
    popup_open, popup_closed = asyncio.Event(), asyncio.Event()

    async def handle(request):
        calls.append(
            (request.path, request.headers.get("Authorization"), await request.text())
        )
        if request.path == "/pair" and not popup_closed.is_set():
            popup_open.set()
            try:
                await asyncio.Event().wait()
            finally:
                popup_closed.set()
        if request.path == "/unpair":
            return web.Response(status=204)
        return web.json_response(PAIRED if request.path == "/pair" else STATUS)

    app = web.Application()
    app.router.add_route("*", "/{path}", handle)
    runner = web.AppRunner(app, handler_cancellation=True)
    await runner.setup()
    site = web.TCPSite(runner, "127.0.0.1", 0)
    await site.start()
    port = runner.addresses[0][1]
    found = {MAC: DiscoveredPc("MyPC", "127.0.0.1", port)}
    try:
        # Closing the dialog drops the connection to the PC.
        result = await start_flow(hass, found)
        result = await configure(hass, result, {"pc": MAC})
        await asyncio.wait_for(popup_open.wait(), 5)
        hass.config_entries.flow.async_abort(result["flow_id"])
        await asyncio.wait_for(popup_closed.wait(), 5)

        calls.clear()
        result = await start_flow(hass, found)
        result = await configure(hass, result, {"pc": MAC})
        code = result["description_placeholders"]["code"]
        await hass.async_block_till_done()
        result = await configure(hass, result)
        await hass.async_block_till_done()
        assert state(hass) == "on"
        await hass.config_entries.async_remove(result["result"].entry_id)
    finally:
        await runner.cleanup()
    assert (calls[0][0], calls[0][1]) == ("/pair", None)
    assert json.loads(calls[0][2]) == {"code": code}
    assert calls[1][:2] == ("/status", "Bearer secret-key")
    assert calls[-1] == ("/unpair", "Bearer secret-key", "")
