import argparse
import asyncio
import json
import sys

from bleak import BleakClient, BleakScanner

SERVICE_UUID = "b0a10001-0000-1000-8000-00805f9b34fb"
STATUS_UUID = "b0a10002-0000-1000-8000-00805f9b34fb"
PARAM_UUID = "b0a10003-0000-1000-8000-00805f9b34fb"


async def find_device(timeout: float):
    print("Scanning for OPTO-GEPARD; press GPIO-14 pairing button...", file=sys.stderr)
    devices = await BleakScanner.discover(timeout=timeout)
    matches = [d for d in devices if d.name and "OPTO-GEPARD" in d.name.upper()]
    if not matches:
        raise RuntimeError("OPTO-GEPARD not found in pairing window")
    return matches[0]


async def connect(address: str | None, timeout: float):
    device = address
    if not address:
        found = await find_device(timeout)
        device = found.address
    return BleakClient(device)


async def scan_command(timeout: float):
    devices = await BleakScanner.discover(timeout=timeout)
    for d in devices:
        print(json.dumps({"name": d.name, "address": d.address}))


async def status_command(address: str | None, timeout: float, duration: float):
    async with await connect(address, timeout) as client:
        def notify(_sender, data):
            print(data.decode("utf-8", errors="replace"), flush=True)

        await client.start_notify(STATUS_UUID, notify)
        await asyncio.sleep(duration)
        await client.stop_notify(STATUS_UUID)


async def params_command(address: str | None, timeout: float, json_text: str | None, save: bool):
    async with await connect(address, timeout) as client:
        if json_text:
            payload = json.loads(json_text)
            if save:
                payload["save"] = True
            await client.write_gatt_char(PARAM_UUID, json.dumps(payload).encode())
        value = await client.read_gatt_char(PARAM_UUID)
        print(value.decode("utf-8", errors="replace"))


def build_parser():
    parser = argparse.ArgumentParser(description="OPTO-GEPARD Linux BLE tool")
    sub = parser.add_subparsers(dest="command", required=True)

    scan = sub.add_parser("scan")
    scan.add_argument("--timeout", type=float, default=5.0)

    status = sub.add_parser("status")
    status.add_argument("--address")
    status.add_argument("--timeout", type=float, default=5.0)
    status.add_argument("--duration", type=float, default=10.0)

    params = sub.add_parser("params")
    params.add_argument("--address")
    params.add_argument("--timeout", type=float, default=5.0)
    params.add_argument("--json")
    params.add_argument("--save", action="store_true")

    gui = sub.add_parser("gui")
    gui.add_argument("--address")
    gui.add_argument("--timeout", type=float, default=5.0)
    return parser


def main():
    args = build_parser().parse_args()
    try:
        if args.command == "gui":
            from .gui import launch
            launch(address=args.address, timeout=args.timeout)
        elif args.command == "scan":
            asyncio.run(scan_command(args.timeout))
        elif args.command == "status":
            asyncio.run(status_command(args.address, args.timeout, args.duration))
        else:
            asyncio.run(params_command(args.address, args.timeout, args.json, args.save))
    except (RuntimeError, json.JSONDecodeError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        raise SystemExit(1)


if __name__ == "__main__":
    main()
