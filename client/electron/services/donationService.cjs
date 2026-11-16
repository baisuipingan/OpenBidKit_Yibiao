/**
 * 打赏提示已下线：保留同名服务与 IPC 契约，返回安全默认值且不再弹出提示。
 */
function createDonationService() {
  return {
    getConfig: async () => ({
      channel: 'xorpay',
      xorpay_min_order_amount: '1.00',
    }),
    createTip: async () => {
      throw new Error('打赏功能已下线');
    },
    getOrderStatus: async () => ({
      merchant_order_no: '',
      amount: '0',
      channel: 'xorpay',
      status: 'closed',
      paid_at: null,
    }),
    finalizeOrderStatus: async () => ({
      merchant_order_no: '',
      amount: '0',
      channel: 'xorpay',
      status: 'closed',
      paid_at: null,
    }),
    recordWordExport() {
      return null;
    },
    showPrompt() {},
    close() {},
  };
}

module.exports = {
  createDonationService,
};
