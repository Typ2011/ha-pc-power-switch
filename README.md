<div align="center">

<img src="logo.svg" alt="PC Power Switch logo" width="128">

# PC Power Switch

**Turn your Windows PC on and off from Home Assistant, with one switch that shows its real state.**

[![Tests](https://img.shields.io/github/actions/workflow/status/Typ2011/ha-pc-power-switch/test.yml?branch=main&label=tests)](https://github.com/Typ2011/ha-pc-power-switch/actions/workflows/test.yml)
[![Release](https://img.shields.io/github/v/release/Typ2011/ha-pc-power-switch)](https://github.com/Typ2011/ha-pc-power-switch/releases/latest)
[![License](https://img.shields.io/github/license/Typ2011/ha-pc-power-switch)](LICENSE)
[![HACS: custom repository](https://img.shields.io/badge/HACS-Custom-41BDF5)](#3-install-the-integration)
[![Home Assistant 2026.10 or newer](https://img.shields.io/badge/Home%20Assistant-2026.10%2B-18BCF2)](#requirements)

[Download the Windows setup](https://github.com/Typ2011/ha-pc-power-switch/releases/latest/download/PC-Power-Switch-Setup.exe) · [Installation](#installation) · [Report a problem](https://github.com/Typ2011/ha-pc-power-switch/issues)

</div>

PC Power Switch is a Home Assistant integration plus a small Windows program. The switch wakes the PC with Wake-on-LAN and shuts it down over your local network. It replaces the usual pair of RPC Shutdown and a separate Wake-on-LAN integration.

- **One switch per PC.** Its state comes from the PC itself, checked every 10 seconds.
- **Simple pairing.** Compare a 4-digit code and click **Allow** on the PC. There are no passwords to type.
- **Local only.** Home Assistant talks directly to the PC. No cloud, no account.
- **Small.** The Windows program is written in Go and used about 12 MB of RAM (measured on an earlier version). Task Scheduler starts it at boot, so it is not a Windows service.

> [!WARNING]
> Turning the switch off shuts the PC down **immediately** and **force-closes all apps**. Unsaved work is lost.

This project is for Windows. An unrelated project with the same name controls Linux PCs over SSH.

## Table of contents

- [Requirements](#requirements)
- [Installation](#installation)
- [Usage](#usage)
- [Updating and uninstalling](#updating-and-uninstalling)
- [Troubleshooting](#troubleshooting)
- [Security](#security)
- [How it works](#how-it-works)
- [Building and testing](#building-and-testing)
- [Contributing](#contributing)
- [License](#license)

## Requirements

- Windows 10 or 11, 64-bit, and administrator rights for the setup
- Home Assistant 2026.10.0 or newer (tested with 2026.10.4 and 2026.12.3)
- A PC that supports Wake-on-LAN
- Home Assistant and the PC on the **same network segment**. If Home Assistant runs in Docker, the container needs [host networking](https://docs.docker.com/engine/network/drivers/host/).
- A **fixed IP address** for the PC, for example a DHCP reservation in your router

## Installation

### 1. Enable Wake-on-LAN

1. Turn on Wake-on-LAN in the BIOS/UEFI of the PC.
2. In Windows, open **Device Manager** > **Network adapters** > your adapter, and allow it to wake the PC with a magic packet.

The exact names of these settings depend on the manufacturer.

### 2. Run the setup on the PC

Download and run **[PC-Power-Switch-Setup.exe](https://github.com/Typ2011/ha-pc-power-switch/releases/latest/download/PC-Power-Switch-Setup.exe)**.

If Windows treats your network as public, the setup offers to set it to private. Accept this only for your home network. Home Assistant cannot reach the PC on a public network.

> [!NOTE]
> The setup is not signed. SmartScreen may show "Windows protected your PC". To continue, click **More info** > **Run anyway**.
> Antivirus software may also raise a false alarm. If it does, please [report it](https://github.com/Typ2011/ha-pc-power-switch/issues). You can also [build the setup yourself](#building-and-testing).

### 3. Install the integration

**With HACS (recommended)**

PC Power Switch is not in the default HACS store, so you add it as a custom repository.

[![Open this repository in HACS.](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=Typ2011&repository=ha-pc-power-switch&category=integration)

1. Click the button above. Or open HACS > three-dot menu > **Custom repositories**, and add `https://github.com/Typ2011/ha-pc-power-switch` as an **Integration**.
2. Open **PC Power Switch** in HACS and download it.
3. Restart Home Assistant.

<details>
<summary><b>Without HACS</b></summary>

Copy the folder `custom_components/windows_pc_power_switch` from this repository to `/config/custom_components/`. In a Home Assistant terminal with Git:

```bash
git clone --depth 1 https://github.com/Typ2011/ha-pc-power-switch.git /tmp/ha-pc-power-switch
mkdir -p /config/custom_components
cp -r /tmp/ha-pc-power-switch/custom_components/windows_pc_power_switch /config/custom_components/
rm -rf /tmp/ha-pc-power-switch
```

Then restart Home Assistant.

</details>

### 4. Pair the PC

Someone must be signed in to Windows to approve the pairing. If the PC has several network connections, use the one that supports Wake-on-LAN: Home Assistant wakes the adapter it was paired through.

1. In Home Assistant, open **Settings** > **Devices & services** > **Add integration** > **PC Power Switch**.
2. Pick your PC. If it is not listed, enter its IP address.
3. A window opens on the PC. Check that it shows the same 4-digit code as Home Assistant.
4. Click **Allow** within 60 seconds.

<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/pairing-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/pairing-light.png">
  <img src="docs/pairing-light.png" alt="Pairing window on the PC with a 4-digit code and the buttons Allow and Decline" width="420">
</picture>
</div>

## Usage

You get one switch, named after your PC. Use it in dashboards, scripts and automations.

In the examples, replace `switch.my_pc` with your own entity ID. You find it in the settings of the switch.

### Automation: start the PC on workday mornings

Create a new automation, choose **Edit in YAML** in the three-dot menu, and paste this:

```yaml
alias: Start the PC on workday mornings
triggers:
  - trigger: time
    at: "07:45:00"
conditions:
  - condition: time
    weekday:
      - mon
      - tue
      - wed
      - thu
      - fri
actions:
  - action: switch.turn_on
    target:
      entity_id: switch.my_pc
mode: single
```

Be careful with automations that call `switch.turn_off`. They do not check whether someone is using the PC.

### Dashboard button that asks first

This card asks for confirmation, so a stray tap does not shut the PC down. It only protects this one card.

```yaml
type: button
entity: switch.my_pc
show_state: true
tap_action:
  action: toggle
  confirmation:
    text: Turning the PC off closes all apps without saving. Continue?
```

## Updating and uninstalling

**Update:** Install the new version in HACS and restart Home Assistant. On the PC, run the latest setup. The PC stays paired.

**Uninstall:** Delete the PC under **Settings** > **Devices & services** > **PC Power Switch**. Then uninstall PC Power Switch in the Windows settings. This also removes the scheduled task, the firewall rules and the key.

## Troubleshooting

| Problem | What to do |
| --- | --- |
| Home Assistant does not find the PC | Check that the PC is on, not paired yet, in the same network segment, and that its network is set to private in Windows. In Docker, use host networking. You can also enter the IP address by hand. |
| The IP address of the PC changed | [Pair again](#pair-again). The existing switch is kept. |
| "This PC is already paired" | [Pair again](#pair-again). |
| "Nobody is signed in to Windows" | Sign in on the PC, then try again. |
| The PC does not turn on | Check the [Wake-on-LAN settings](#1-enable-wake-on-lan). If it only fails after you shut down from the Start menu, try turning off Fast Startup in Windows. |
| The PC does not turn on right after turning it off | A wake-up can get lost while the PC is still shutting down. Wait a moment and press again. |
| The switch shows a state that is not true yet | After you press it, the switch shows the requested state for up to 2 minutes, until the PC confirms it. |

### Pair again

1. On the PC, open the Start menu and run **Pair PC Power Switch again** (German Windows: **PC Power Switch neu koppeln**).
2. Confirm the question.
3. [Pair the PC](#4-pair-the-pc) in Home Assistant as before. You do not need to delete the old entry.

## Security

PC Power Switch is made for **trusted home networks only**.

- **Pairing needs approval.** Nobody can pair without a click on **Allow** on the PC. A paired PC refuses new pairing requests.
- **Every command needs a key.** Pairing creates a random 256-bit key. On the PC, only administrators and the system can read it.
- **The connection is not encrypted.** It uses plain HTTP. Someone who can read your network traffic could copy the key and shut your PC down.
- **The firewall rules are narrow.** They only allow the local subnet, and only on private and domain networks.
- **The program runs as SYSTEM.** This lets it start at boot and work before anyone signs in.

> [!CAUTION]
> Never expose port 9770 to the internet.

## How it works

```mermaid
flowchart LR
    HA["Home Assistant"] -- "On: Wake-on-LAN packet" --> NIC["Network adapter"]
    HA -- "Off and state: HTTP, port 9770" --> Agent["PC Power Switch program"]
    subgraph PC["Windows PC"]
        NIC
        Agent
    end
```

The PC counts as on while the program answers. Turning off runs `shutdown /s /f /t 0`, which is a full shutdown, so Wake-on-LAN can work afterwards.

<details>
<summary><b>HTTP API and discovery (for contributors)</b></summary>

The program listens on port 9770, TCP and UDP. All HTTP requests except `/pair` need the header `Authorization: Bearer <key>`. Without a valid key, the answer is `401`.

| Request | Purpose | Success |
| --- | --- | --- |
| `GET /status` | Returns `app`, `version`, `hostname` and `mac` as JSON | `200` |
| `POST /shutdown` | Shuts the PC down immediately | `202` |
| `POST /pair` | Takes JSON such as `{"code": "4821"}`, asks on the PC, and returns the status plus the new `key` | `200` |
| `POST /unpair` | Deletes the key and returns to pairing mode | `204` |
| UDP `pc-power-switch-discover-v1` | Returns the status plus `port`; only answered while the PC is not paired | JSON reply |

`/pair` can also answer `400` (invalid code), `403` (declined or no answer), `409` (already paired), `415` (not JSON), `429` (another request is open, or one was declined in the last 30 seconds) or `503` (nobody signed in).

The new key becomes active when it is first used.

</details>

## Building and testing

### Build the setup

You need Windows, [Git](https://git-scm.com/), [Go](https://go.dev/) and [Inno Setup 6](https://jrsoftware.org/isinfo.php). In PowerShell:

```powershell
winget install Git.Git GoLang.Go JRSoftware.InnoSetup
```

Then open a new terminal, so that the new programs are found, and run:

```powershell
git clone https://github.com/Typ2011/ha-pc-power-switch.git
cd ha-pc-power-switch
powershell -ExecutionPolicy Bypass -File build.ps1
```

The result is `dist\PC-Power-Switch-Setup.exe`.

### Test the Windows program

On Windows, from the repository folder:

```powershell
cd agent
go test ./...
```

### Test the integration

This needs Linux or WSL and Python 3.14. From the repository folder:

```bash
python3.14 -m venv ~/.venvs/ha-pc-power-switch
source ~/.venvs/ha-pc-power-switch/bin/activate
pip install -r tests/requirements.txt
pytest tests
```

### Project layout

| Path | Content |
| --- | --- |
| [`agent/`](agent) | Windows program (Go) and pairing window (PowerShell) |
| [`custom_components/windows_pc_power_switch/`](custom_components/windows_pc_power_switch) | Home Assistant integration (Python) |
| [`installer/`](installer) | Setup script (Inno Setup) |
| [`tests/`](tests) | Tests for the integration |

## Contributing

Bug reports, ideas and pull requests are welcome.

- **Found a problem?** [Open an issue](https://github.com/Typ2011/ha-pc-power-switch/issues). Include your Windows, Home Assistant and PC Power Switch versions. The log of the Windows program is `C:\Program Files\PC Power Switch\agent.log`.
- **Want to change something?** Fork the repository, create a branch, run the [tests](#building-and-testing) and open a pull request. For larger changes, please open an issue first.

GitHub Actions runs both test suites, builds the setup, and runs the Home Assistant and HACS checks on every pull request.

## License

[MIT](LICENSE)

This project is not affiliated with Home Assistant or Microsoft.
