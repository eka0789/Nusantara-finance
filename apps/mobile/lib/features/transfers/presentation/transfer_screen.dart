import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/connectivity/connectivity_provider.dart';
import '../../../core/money/money_formatter.dart';
import '../../../core/network/api_client.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';
import '../../accounts/domain/financial_models.dart';
import '../../accounts/presentation/financial_providers.dart';

/// Screen 11: Internal Transfer screen.
/// Enforces explicit confirmation sheet and NEVER assumes success before backend confirmation.
class TransferScreen extends ConsumerStatefulWidget {
  const TransferScreen({super.key, this.initialSourceWalletId});

  final String? initialSourceWalletId;

  @override
  ConsumerState<TransferScreen> createState() => _TransferScreenState();
}

class _TransferScreenState extends ConsumerState<TransferScreen> {
  late final TextEditingController _sourceCtrl;
  final _destCtrl = TextEditingController();
  final _amountCtrl = TextEditingController();
  final _descCtrl = TextEditingController();

  bool _submitting = false;
  TransactionModel? _confirmedTx;
  String? _statusWarning;
  String? _error;

  @override
  void initState() {
    super.initState();
    _sourceCtrl = TextEditingController(text: widget.initialSourceWalletId ?? '');
  }

  @override
  void dispose() {
    _sourceCtrl.dispose();
    _destCtrl.dispose();
    _amountCtrl.dispose();
    _descCtrl.dispose();
    super.dispose();
  }

  Future<void> _onReviewAndSubmit() async {
    final amount = int.tryParse(_amountCtrl.text.trim()) ?? 0;
    if (_sourceCtrl.text.trim().isEmpty || _destCtrl.text.trim().isEmpty || amount <= 0) {
      setState(() => _error = 'Please enter valid source wallet, destination wallet, and positive integer amount.');
      return;
    }

    final confirmed = await showFinancialConfirmationSheet(
      context,
      title: 'Confirm Internal Transfer',
      recipientLabel: _destCtrl.text.trim(),
      amountMinor: amount,
      feeMinor: 0,
      currency: 'IDR',
      note: _descCtrl.text.trim(),
    );
    if (!confirmed || !mounted) return;

    setState(() {
      _submitting = true;
      _error = null;
      _statusWarning = null;
      _confirmedTx = null;
    });

    try {
      final tx = await ref.read(financialRepositoryProvider).submitInternalTransfer(
            sourceWalletId: _sourceCtrl.text.trim(),
            destinationWalletId: _destCtrl.text.trim(),
            amount: amount,
            description: _descCtrl.text.trim().isEmpty ? 'Mobile transfer' : _descCtrl.text.trim(),
          );
      if (!mounted) return;
      setState(() => _confirmedTx = tx);
      ref.invalidate(accountsProvider);
      ref.invalidate(transactionsProvider);
    } on ApiException catch (e) {
      if (!mounted) return;
      if (e.isAmbiguousTimeout) {
        // Never assume success OR failure on timeout — surface UNKNOWN state guidance.
        setState(() => _statusWarning = 'Status UNKNOWN: ${e.message}');
      } else {
        setState(() => _error = '${e.code}: ${e.message}');
      }
    } catch (_) {
      if (mounted) setState(() => _error = 'Transfer could not be verified. Please check Transaction History.');
    } finally {
      if (mounted) setState(() => _submitting = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final isOnline = ref.watch(isOnlineProvider);

    return Scaffold(
      appBar: AppBar(title: const Text('Transfer Funds')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(20),
              children: [
                TextField(
                  key: const Key('transfer_source_field'),
                  controller: _sourceCtrl,
                  decoration: const InputDecoration(labelText: 'Source Wallet ID'),
                ),
                const SizedBox(height: 14),
                TextField(
                  key: const Key('transfer_dest_field'),
                  controller: _destCtrl,
                  decoration: const InputDecoration(labelText: 'Destination Wallet ID'),
                ),
                const SizedBox(height: 14),
                TextField(
                  key: const Key('transfer_amount_field'),
                  controller: _amountCtrl,
                  keyboardType: TextInputType.number,
                  decoration: const InputDecoration(labelText: 'Amount (IDR, integer)'),
                ),
                const SizedBox(height: 14),
                TextField(
                  key: const Key('transfer_desc_field'),
                  controller: _descCtrl,
                  decoration: const InputDecoration(labelText: 'Description (optional)'),
                ),
                if (_error != null) ...[
                  const SizedBox(height: 14),
                  Text(_error!, key: const Key('transfer_error_text'), style: const TextStyle(color: AppColors.error)),
                ],
                if (_statusWarning != null) ...[
                  const SizedBox(height: 14),
                  Card(
                    color: AppColors.goldSoft,
                    child: Padding(
                      padding: const EdgeInsets.all(14),
                      child: Text(
                        _statusWarning!,
                        key: const Key('transfer_unknown_warning'),
                        style: const TextStyle(color: AppColors.warning, fontWeight: FontWeight.w600),
                      ),
                    ),
                  ),
                ],
                if (_confirmedTx != null) ...[
                  const SizedBox(height: 16),
                  Card(
                    key: const Key('transfer_receipt_card'),
                    child: Padding(
                      padding: const EdgeInsets.all(16),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            'Backend Status: ${_confirmedTx!.status}',
                            style: const TextStyle(fontSize: 16, fontWeight: FontWeight.bold, color: AppColors.success),
                          ),
                          const SizedBox(height: 6),
                          Text('Reference: ${_confirmedTx!.reference}'),
                          Text('Amount: ${MoneyFormatter.format(_confirmedTx!.amount, _confirmedTx!.currency)}'),
                        ],
                      ),
                    ),
                  ),
                ],
                const SizedBox(height: 24),
                ElevatedButton(
                  key: const Key('transfer_review_btn'),
                  onPressed: (_submitting || !isOnline) ? null : _onReviewAndSubmit,
                  child: _submitting
                      ? const CircularProgressIndicator(color: AppColors.white)
                      : const Text('Review Transfer'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
