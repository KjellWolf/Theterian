import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_blue_plus/flutter_blue_plus.dart';
import 'package:permission_handler/permission_handler.dart';

const serviceUuid = 'b0a10001-0000-1000-8000-00805f9b34fb';
const statusUuid = 'b0a10002-0000-1000-8000-00805f9b34fb';
const paramUuid = 'b0a10003-0000-1000-8000-00805f9b34fb';

void main() => runApp(const OptoGepardApp());

class OptoGepardApp extends StatelessWidget {
  const OptoGepardApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'OPTO-GEPARD',
      theme: ThemeData(colorSchemeSeed: Colors.blue, useMaterial3: true),
      home: const DevicePage(),
    );
  }
}

class DevicePage extends StatefulWidget {
  const DevicePage({super.key});

  @override
  State<DevicePage> createState() => _DevicePageState();
}

class _DevicePageState extends State<DevicePage> {
  StreamSubscription<List<ScanResult>>? scanSubscription;
  final devices = <BluetoothDevice>{};

  @override
  void initState() {
    super.initState();
    requestPermissions();
  }

  Future<void> requestPermissions() async {
    await [Permission.bluetoothScan, Permission.bluetoothConnect].request();
  }

  Future<void> startScan() async {
    devices.clear();
    setState(() {});
    await FlutterBluePlus.startScan(timeout: const Duration(seconds: 8));
    scanSubscription?.cancel();
    scanSubscription = FlutterBluePlus.scanResults.listen((results) {
      setState(() {
        for (final result in results) {
          if (result.device.platformName.contains('OPTO-GEPARD')) {
            devices.add(result.device);
          }
        }
      });
    });
  }

  @override
  void dispose() {
    scanSubscription?.cancel();
    FlutterBluePlus.stopScan();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('OPTO-GEPARD auswählen')),
      body: Column(children: [
        Padding(
          padding: const EdgeInsets.all(16),
          child: FilledButton.icon(
            onPressed: startScan,
            icon: const Icon(Icons.bluetooth_searching),
            label: const Text('Nur im Pairing-Fenster scannen'),
          ),
        ),
        Expanded(
          child: ListView(
            children: devices.map((device) => ListTile(
              leading: const Icon(Icons.memory),
              title: Text(device.platformName.isEmpty ? 'OPTO-GEPARD' : device.platformName),
              subtitle: Text(device.remoteId.str),
              trailing: const Icon(Icons.chevron_right),
              onTap: () async {
                await device.connect(timeout: const Duration(seconds: 12));
                if (!context.mounted) return;
                Navigator.of(context).push(MaterialPageRoute(
                  builder: (_) => DashboardPage(device: device),
                ));
              },
            )).toList(),
          ),
        ),
      ]),
    );
  }
}

class DashboardPage extends StatefulWidget {
  final BluetoothDevice device;
  const DashboardPage({super.key, required this.device});

  @override
  State<DashboardPage> createState() => _DashboardPageState();
}

class _DashboardPageState extends State<DashboardPage> {
  Map<String, dynamic> status = {};
  Map<String, dynamic> params = {};
  BluetoothCharacteristic? statusChar;
  BluetoothCharacteristic? paramChar;
  StreamSubscription<List<int>>? statusSubscription;

  @override
  void initState() {
    super.initState();
    setup();
  }

  Future<void> setup() async {
    await widget.device.discoverServices();
    final services = await widget.device.servicesList;
    final service = services.firstWhere((s) => s.uuid.str.toLowerCase() == serviceUuid);
    for (final characteristic in service.characteristics) {
      if (characteristic.uuid.str.toLowerCase() == statusUuid) statusChar = characteristic;
      if (characteristic.uuid.str.toLowerCase() == paramUuid) paramChar = characteristic;
    }
    if (statusChar != null) {
      await statusChar!.setNotifyValue(true);
      statusSubscription = statusChar!.onValueReceived.listen((value) {
        final decoded = jsonDecode(utf8.decode(value));
        if (mounted) setState(() => status = Map<String, dynamic>.from(decoded));
      });
    }
    await readParams();
  }

  Future<void> readParams() async {
    if (paramChar == null) return;
    final value = await paramChar!.read();
    final decoded = jsonDecode(utf8.decode(value));
    if (mounted) setState(() => params = Map<String, dynamic>.from(decoded));
  }

  Future<void> writeParams() async {
    if (paramChar == null) return;
    await paramChar!.write(utf8.encode(jsonEncode(params)), withoutResponse: false);
    await readParams();
  }

  @override
  void dispose() {
    statusSubscription?.cancel();
    widget.device.disconnect();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return DefaultTabController(
      length: 2,
      child: Scaffold(
        appBar: AppBar(
          title: const Text('OPTO-GEPARD'),
          bottom: const TabBar(tabs: [
            Tab(text: 'Status'),
            Tab(text: 'Parameter'),
          ]),
        ),
        body: TabBarView(children: [
          status.isEmpty
              ? const Center(child: CircularProgressIndicator())
              : GridView.count(
                  padding: const EdgeInsets.all(12),
                  crossAxisCount: MediaQuery.of(context).sizeWidth > 700 ? 4 : 2,
                  childAspectRatio: 1.45,
                  crossAxisSpacing: 8,
                  mainAxisSpacing: 8,
                  children: [
                    _statusCard('Batterie', status['vbat'], Icons.battery_full, Colors.green),
                    _statusCard('Stufe', status['stage'], Icons.electric_bolt, Colors.orange),
                    _statusCard('System', status['armed'] == 1 ? 'ARMED' : 'DISARMED', Icons.security, status['armed'] == 1 ? Colors.green : Colors.blue),
                    _statusCard('BLE Pairing', status['pairing'] == 1 ? 'Aktiv' : 'Inaktiv', Icons.bluetooth, status['pairing'] == 1 ? Colors.cyan : Colors.grey),
                    _statusCard('Left PWM', status['left'], Icons.swap_horiz, Colors.indigo),
                    _statusCard('Right PWM', status['right'], Icons.swap_horiz, Colors.indigo),
                    _statusCard('Azimuth', status['az'], Icons.rotate_right, Colors.teal),
                    _statusCard('Elevation', status['el'], Icons.height, Colors.teal),
                    _statusCard('Status LED', status['led'] ?? '—', Icons.lightbulb, Colors.amber),
                  ],
                ),
          params.isEmpty
              ? const Center(child: CircularProgressIndicator())
              : ListView(padding: const EdgeInsets.all(16), children: [
                  ...params.entries.where((e) => e.key != 'save').map((entry) {
                    if (entry.value is num) {
                      return ListTile(
                        title: Text(entry.key),
                        subtitle: TextField(
                          keyboardType: const TextInputType.numberWithOptions(decimal: true),
                          controller: TextEditingController(text: '${entry.value}')..selection = TextSelection.collapsed(offset: '${entry.value}'.length),
                          onChanged: (text) {
                            final number = num.tryParse(text);
                            if (number != null) params[entry.key] = number;
                          },
                        ),
                      );
                    }
                    return const SizedBox.shrink();
                  }),
                  const SizedBox(height: 16),
                  FilledButton(onPressed: writeParams, child: const Text('Parameter anwenden')),
                  const SizedBox(height: 8),
                  OutlinedButton(onPressed: () async {
                    params['save'] = true;
                    await writeParams();
                    params.remove('save');
                  }, child: const Text('Anwenden und dauerhaft speichern')),
                ]),
        ]),
      ),
    );
  }

  Widget _statusCard(String title, dynamic value, IconData icon, Color color) {
    return Card(
      color: Colors.white,
      elevation: 4,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          Icon(icon, size: 32, color: color),
          const SizedBox(height: 8),
          Text(title, style: const TextStyle(fontSize: 16, fontWeight: FontWeight.bold)),
          const SizedBox(height: 4),
          Text(value.toString(), style: TextStyle(fontSize: 14, color: Colors.black54)),
        ]),
      ),
    );
  }
}
