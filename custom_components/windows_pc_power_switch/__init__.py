"""The PC Power Switch integration."""

import logging

from aiohttp import ClientError

from homeassistant.const import Platform
from homeassistant.core import HomeAssistant

from .api import InvalidAuth, UnexpectedResponse, async_unpair
from .coordinator import PcConfigEntry, PcCoordinator

_LOGGER = logging.getLogger(__name__)

PLATFORMS = [Platform.SWITCH]


async def async_setup_entry(hass: HomeAssistant, entry: PcConfigEntry) -> bool:
    """Set up a PC."""
    coordinator = PcCoordinator(hass, entry)
    await coordinator.async_config_entry_first_refresh()
    entry.runtime_data = coordinator
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    return True


async def async_unload_entry(hass: HomeAssistant, entry: PcConfigEntry) -> bool:
    """Unload a PC."""
    return await hass.config_entries.async_unload_platforms(entry, PLATFORMS)


async def async_remove_entry(hass: HomeAssistant, entry: PcConfigEntry) -> None:
    """Put the PC back into pairing mode, if it is reachable."""
    try:
        await async_unpair(hass, entry.data)
    except (ClientError, TimeoutError, InvalidAuth, UnexpectedResponse) as err:
        # Not repr(err): for some aiohttp errors it contains the key.
        _LOGGER.warning(
            "Could not unpair %s (%s). To pair it again, first search for"
            " PC Power Switch in the Start menu of the PC and choose to pair again",
            entry.title,
            str(err) or type(err).__name__,
        )
