// Agent 失败诊断上报要求服务端校验 X-Yibiao-License 授权头，客户端授权体系移除后不再上报。
// 保留同名接口，调用方无需改动；将来重新接入鉴权时在这里恢复实现。

function createAgentErrorReporter() {
  return {
    reportFailure() {
      return Promise.resolve();
    },
    close() {},
  };
}

module.exports = {
  createAgentErrorReporter,
};
