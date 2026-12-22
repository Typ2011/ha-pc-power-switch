"""Config flow for the PC Power Switch integration."""

import asyncio
import secrets
from typing import Any

from aiohttp import ClientError
import voluptuous as vol

from homeassistant.config_entries import ConfigFlow, ConfigFlowResult
from homeassistant.const import CONF_API_KEY, CONF_HOST, CONF_MAC, CONF_PORT
from homeassistant.helpers import config_validation as cv
from homeassistant.helpers.selector import (
    SelectOptionDict,
    SelectSelector,
    SelectSelectorConfig,
    SelectSelectorMode,
)

from .api import (
    InvalidAuth,
    PairingRefused,
    UnexpectedResponse,
    async_get_status,
    async_pair,
    parse_mac,
)
from .const import DEFAULT_PORT, DOMAIN
from .discovery import DiscoveredPc, async_discover

CONF_PC = "pc"
MANUAL = "manual"

MANUAL_SCHEMA = vol.Schema(
    {
        vol.Required(CONF_HOST): str,
        vol.Required(CONF_PORT, default=DEFAULT_PORT): cv.port,
    }
)


class PcPowerSwitchConfigFlow(ConfigFlow, domain=DOMAIN):
    """Handle the setup of a PC."""

    _found: dict[str, DiscoveredPc]
    _host: str
    _port: int
    _code: str
    _pair_task: asyncio.Task[str | None] | None = None
    _error: str
    _title: str
    _data: dict[str, Any]

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Search for PCs and let the user pick one."""
        if user_input is not None:
            if user_input[CONF_PC] == MANUAL:
                return await self.async_step_manual()
            _, self._host, self._port = self._found[user_input[CONF_PC]]
            return await self.async_step_pair()

        self._found = await async_discover(self.hass)
        if not self._found:
            return await self.async_step_not_found()
        options = [
            SelectOptionDict(value=mac, label=f"{pc.hostname} ({pc.host})")
            for mac, pc in self._found.items()
        ]
        options.append(SelectOptionDict(value=MANUAL, label=MANUAL))
        return self.async_show_form(
            step_id="user",
            data_schema=vol.Schema(
                {
                    vol.Required(CONF_PC): SelectSelector(
                        SelectSelectorConfig(
                            options=options,
                            mode=SelectSelectorMode.LIST,
                            translation_key=CONF_PC,
                        )
                    )
                }
            ),
        )

    async def async_step_not_found(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Offer to search again."""
        return self.async_show_menu(
            step_id="not_found", menu_options=["user", "manual"]
        )

    async def async_step_manual(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Ask for the address of the PC."""
        if user_input is None:
            return self.async_show_form(step_id="manual", data_schema=MANUAL_SCHEMA)
        self._host = user_input[CONF_HOST]
        self._port = user_input[CONF_PORT]
        return await self.async_step_pair()

    async def async_step_pair(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Show the code while the PC waits for the user's click."""
        if self._pair_task is None:
            self._code = f"{secrets.randbelow(10000):04}"
            # Not eager: if the task were already done here, Home Assistant would
            # pass the submitted input on to the failed step, which would retry
            # in an endless loop.
            self._pair_task = self.hass.async_create_task(
                self._async_pair(), eager_start=False
            )
        if not self._pair_task.done():
            return self.async_show_progress(
                step_id="pair",
                progress_action="pair",
                description_placeholders={"code": self._code},
                progress_task=self._pair_task,
            )
        error = self._pair_task.result()
        self._pair_task = None
        if error:
            self._error = error
            return self.async_show_progress_done(next_step_id="failed")
        return self.async_show_progress_done(next_step_id="finish")

    async def _async_pair(self) -> str | None:
        """Pair with the PC and return the error, if any."""
        try:
            pc = await async_pair(self.hass, self._host, self._port, self._code)
            mac = parse_mac(pc.get("mac"))
            if not mac:
                return "no_mac"
            self._title = pc["hostname"]
            self._data = {
                CONF_HOST: self._host,
                CONF_PORT: self._port,
                CONF_API_KEY: pc["key"],
                CONF_MAC: mac,
            }
        except PairingRefused as err:
            return err.reason
        except InvalidAuth, UnexpectedResponse:
            return "unexpected"
        except ClientError, TimeoutError:
            return "cannot_connect"
        return None

    async def async_step_failed(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Show why pairing failed and offer to try again."""
        if user_input is not None:
            return await self.async_step_pair()
        return self.async_show_form(step_id="failed", errors={"base": self._error})

    async def async_step_finish(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Confirm the key and create the entry, or repair the existing one."""
        # The PC leaves pairing mode when the key is first used. Do that only here:
        # this step does not run if the dialog is gone, and the PC would be paired
        # without an entry.
        try:
            await async_get_status(self.hass, self._data)
        except InvalidAuth, UnexpectedResponse:
            self._error = "unexpected"
            return await self.async_step_failed()
        except ClientError, TimeoutError:
            self._error = "cannot_connect"
            return await self.async_step_failed()
        entry = await self.async_set_unique_id(
            self._data[CONF_MAC], raise_on_progress=False
        )
        if entry:
            return self.async_update_reload_and_abort(
                entry, data_updates=self._data, reason="connection_updated"
            )
        return self.async_create_entry(title=self._title, data=self._data)
