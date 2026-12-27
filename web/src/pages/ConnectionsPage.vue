<script setup lang="ts">
import PageHeader from '@/components/ui/PageHeader.vue'
import LiveConnections from '@/components/LiveConnections.vue'
</script>

<template>
  <section class="page">
    <PageHeader title="实时连接" />
    <LiveConnections />
  </section>
</template>
