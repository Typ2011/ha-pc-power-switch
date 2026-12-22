"""Polling of the PC state."""

from datetime import timedelta
import logging

from aiohttp import ClientConnectionError, ClientError

from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers.update_coordinator import DataUpdateCoordinator, UpdateFailed

from .api import InvalidAuth, UnexpectedResponse, async_get_status
from .const import DOMAIN

_LOGGER = logging.getLogger(__name__)

type PcConfigEntry = ConfigEntry[PcCoordinator]


class PcCoordinator(DataUpdateCoordinator[bool]):
    """Polls whether the PC is on."""

    config_entry: PcConfigEntry

    def __init__(self, hass: HomeAssistant, entry: PcConfigEntry) -> None:
        """Initialize the coordinator."""
        super().__init__(
            hass,
            _LOGGER,
            config_entry=entry,
            name=DOMAIN,
            update_interval=timedelta(seconds=10),
        )

    async def _async_update_data(self) -> bool:
        try:
            await async_get_status(self.hass, self.config_entry.data)
        except ClientConnectionError, TimeoutError:
            return False
        except (InvalidAuth, UnexpectedResponse, ClientError) as err:
            raise UpdateFailed(f"PC is on but misconfigured: {err}") from err
        return True
