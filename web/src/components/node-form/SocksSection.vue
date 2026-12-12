<template>
  <div class="settings-box">
    <div class="section-label">
      SOCKS5
    </div>
    <p class="protocol-note">
      SOCKS5 节点无需协议设置，Panel 会为每个用户自动分配独立的用户名和密码进行鉴权，并按用户归属流量与设备。
    </p>
  </div>
</template>

<style scoped>
.section-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--color-text-secondary);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.protocol-note {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: 12px;
}
</style>
