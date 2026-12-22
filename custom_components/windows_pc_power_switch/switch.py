"""Switch that turns the PC on and off."""

from datetime import datetime
from typing import Any

from homeassistant.components import network
from homeassistant.components.switch import SwitchEntity
from homeassistant.const import CONF_MAC
from homeassistant.core import CALLBACK_TYPE, HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.device_registry import CONNECTION_NETWORK_MAC, DeviceInfo
from homeassistant.helpers.entity_platform import AddConfigEntryEntitiesCallback
from homeassistant.helpers.event import async_call_later
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .api import async_shutdown, send_magic_packet
from .const import DOMAIN
from .coordinator import PcConfigEntry, PcCoordinator

HOLD_SECONDS = 120


async def async_setup_entry(
    hass: HomeAssistant,
    entry: PcConfigEntry,
    async_add_entities: AddConfigEntryEntitiesCallback,
) -> None:
    """Set up the switch."""
    async_add_entities([PcSwitch(entry.runtime_data)])


class PcSwitch(CoordinatorEntity[PcCoordinator], SwitchEntity):
    """The PC."""

    _attr_has_entity_name = True
    _attr_name = None

    # Requested state, shown until polling confirms it or the hold expires.
    _target: bool | None = None
    _cancel_expiry: CALLBACK_TYPE | None = None

    def __init__(self, coordinator: PcCoordinator) -> None:
        """Initialize the switch."""
        super().__init__(coordinator)
        entry = coordinator.config_entry
        self._mac = entry.data[CONF_MAC]
        self._attr_unique_id = self._mac
        self._attr_device_info = DeviceInfo(
            identifiers={(DOMAIN, self._mac)},
            connections={(CONNECTION_NETWORK_MAC, self._mac)},
            name=entry.title,
        )

    @property
    def is_on(self) -> bool:
        """Return whether the PC is on."""
        return self.coordinator.data if self._target is None else self._target

    async def async_turn_on(self, **kwargs: Any) -> None:
        """Wake the PC."""
        addresses = await network.async_get_ipv4_broadcast_addresses(self.hass)
        try:
            await self.hass.async_add_executor_job(
                send_magic_packet, self._mac, [str(address) for address in addresses]
            )
        except OSError as err:
            raise HomeAssistantError(f"Sending Wake-on-LAN failed: {err}") from err
        self._hold(True)

    async def async_turn_off(self, **kwargs: Any) -> None:
        """Shut the PC down."""
        await async_shutdown(self.hass, self.coordinator.config_entry.data)
        self._hold(False)

    async def async_will_remove_from_hass(self) -> None:
        """Stop the expiry timer."""
        self._release()

    @callback
    def _hold(self, target: bool) -> None:
        self._release()
        self._target = target
        self._cancel_expiry = async_call_later(self.hass, HOLD_SECONDS, self._expire)
        self.async_write_ha_state()

    @callback
    def _release(self) -> None:
        self._target = None
        if self._cancel_expiry:
            self._cancel_expiry()
            self._cancel_expiry = None

    @callback
    def _expire(self, _now: datetime) -> None:
        self._cancel_expiry = None
        self._release()
        self.async_write_ha_state()

    @callback
    def _handle_coordinator_update(self) -> None:
        if (
            self.coordinator.last_update_success
            and self.coordinator.data is self._target
        ):
            self._release()
        super()._handle_coordinator_update()
