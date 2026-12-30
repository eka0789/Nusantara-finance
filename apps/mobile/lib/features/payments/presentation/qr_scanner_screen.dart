import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/connectivity/connectivity_provider.dart';
import '../../../core/network/api_client.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/domain/financial_models.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 13: QR Scanner & QR payment initiation screen with mandatory confirmation.
class QrScannerScreen extends ConsumerStatefulWidget {
  const QrScannerScreen({super.key});

  @override
  ConsumerState<QrScannerScreen> createState() => _QrScannerScreenState();
}

class _QrScannerScreenState extends ConsumerState<QrScannerScreen> {
  final _walletCtrl = TextEditingController();
  final _merchantCtrl = TextEditingController();
  final _amountCtrl = TextEditingController();
  bool _submitting = false;
  PaymentOrderModel? _order;
  String? _error;

  @override
  void dispose() {
    _walletCtrl.dispose();
    _merchantCtrl.dispose();
    _amountCtrl.dispose();
    super.dispose();
  }

  Future<void> _submitQr() async {
    final amount = int.tryParse(_amountCtrl.text.trim()) ?? 0;
    if (_walletCtrl.text.trim().isEmpty || _merchantCtrl.text.trim().isEmpty || amount <= 0) {
      setState(() => _error = 'Enter wallet ID, merchant label, and positive amount.');
      return;
    }
    final ok = await showFinancialConfirmationSheet(
      context,
      title: 'Confirm QR Payment',
      recipientLabel: _merchantCtrl.text.trim(),
      amountMinor: amount,
      feeMinor: 0,
      currency: 'IDR',
    );
    if (!ok || !mounted) return;

    setState(() {
      _submitting = true;
      _error = null;
    });
    try {
      final order = await ref.read(financialRepositoryProvider).createQrPayment(
            walletId: _walletCtrl.text.trim(),
            merchantLabel: _merchantCtrl.text.trim(),
            amount: amount,
          );
      if (mounted) setState(() => _order = order);
    } on ApiException catch (e) {
      if (mounted) setState(() => _error = e.message);
    } finally {
      if (mounted) setState(() => _submitting = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final isOnline = ref.watch(isOnlineProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('QR Scanner')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(20),
              children: [
                Container(
                  height: 160,
                  decoration: BoxDecoration(
                    color: AppColors.navy,
                    borderRadius: BorderRadius.circular(18),
                    border: Border.all(color: AppColors.gold, width: 2),
                  ),
                  child: const Center(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Icon(Icons.qr_code_scanner, color: AppColors.gold, size: 54),
                        SizedBox(height: 8),
                        Text('Align QR code within frame', style: TextStyle(color: AppColors.white)),
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 20),
                TextField(controller: _walletCtrl, decoration: const InputDecoration(labelText: 'Wallet ID')),
                const SizedBox(height: 12),
                TextField(controller: _merchantCtrl, decoration: const InputDecoration(labelText: 'Merchant Label')),
                const SizedBox(height: 12),
                TextField(controller: _amountCtrl, keyboardType: TextInputType.number, decoration: const InputDecoration(labelText: 'Amount (IDR)')),
                if (_error != null) ...[const SizedBox(height: 10), Text(_error!, style: const TextStyle(color: AppColors.error))],
                if (_order != null) ...[
                  const SizedBox(height: 12),
                  Card(
                    child: ListTile(
                      title: Text('QR Order ${_order!.reference}'),
                      subtitle: Text('Status: ${_order!.status}\nPayload: ${_order!.qrPayload ?? '-'}'),
                    ),
                  ),
                ],
                const SizedBox(height: 20),
                ElevatedButton(
                  onPressed: (_submitting || !isOnline) ? null : _submitQr,
                  child: const Text('Review QR Payment'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
