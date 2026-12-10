<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { TosApiError } from 'tos-app-core'
import type { TosFileDialogResult } from 'tos-app-core'
import { useTosApp } from 'tos-app-core/vue'
import { TosAppShell, TosPreferencesForm, TosFileDialog } from 'tos-app-ui-kit'
import { FilePlus2, FileCheck2, Download, Play, Square, Trash2, Settings2, X, Copy, FolderOpen } from '@lucide/vue'
import { metadata, fileProvider } from './app.ts'
import appIcon from '../packaging/icon.svg'

const { core, language, accessFailure } = useTosApp()
const text = (zh: string, en: string) => language.value === 'en-US' ? en : zh
const algorithms = [{ id: 'sha256', label: 'SHA-256' }, { id: 'sha512', label: 'SHA-512' }, { id: 'sha384', label: 'SHA-384' }, { id: 'sha224', label: 'SHA-224' }, { id: 'sha1', label: 'SHA-1' }, { id: 'md5', label: 'MD5' }]
type Row = { path: string; name: string; size?: number; expected?: string; digests?: Record<string, string>; state: 'waiting' | 'running' | 'done' | 'match' | 'mismatch' | 'error'; error?: unknown }
type Manifest = { algorithm: string; base: string; entries: { name: string; path: string; expected: string }[] }
const tab = ref<'calculate' | 'verify'>('calculate')
const selected = ref(['sha256'])
const exportAlgorithm = ref('sha256')
const verifyAlgorithm = ref('sha256')
const calculateRows = ref<Row[]>([])
const verifyRows = ref<Row[]>([])
const rows = computed(() => tab.value === 'calculate' ? calculateRows.value : verifyRows.value)
const busy = ref(false)
const stopped = ref(false)
const settingsDialog = ref<HTMLDialogElement>()
function openSettings() { settingsDialog.value?.showModal() }
function closeSettings() { settingsDialog.value?.close() }
const showPicker = ref(false)
const pickerMode = ref<'files' | 'manifest' | 'base'>('files')
const manifestPath = ref('')
const manifestBase = ref('')
const pastedManifest = ref('')
const usePaste = ref(false)
const loadingManifest = ref(false)
const error = ref('')
const copied = ref('')
let controller: AbortController | undefined
const lifetime = new AbortController()
onUnmounted(() => { lifetime.abort(); controller?.abort() })
const completed = computed(() => rows.value.filter(row => !['waiting', 'running'].includes(row.state)).length)
const matched = computed(() => verifyRows.value.filter(row => row.state === 'match').length)
const failed = computed(() => rows.value.filter(row => ['error', 'mismatch'].includes(row.state)).length)
const canExport = computed(() => calculateRows.value.length > 0 && calculateRows.value.every(row => row.state === 'done' && row.digests?.[exportAlgorithm.value]))
const commonBase = computed(() => {
  const folders = calculateRows.value.map(row => row.path.split('/').slice(0, -1))
  if (!folders.length) return ''
  // All following components are discarded after the first differing folder.
  let count = 0
  while (count < folders[0]!.length && folders.every(folder => folder[count] === folders[0]![count])) count++
  return folders[0]!.slice(0, count).join('/') || '/'
})
const messages: Record<string, [string, string]> = {
  FILE_ACCESS_DENIED: ['无法读取文件，请检查文件权限。', 'Cannot read the file. Check file permissions.'],
  FILE_NOT_FOUND: ['文件不存在，请检查清单路径或重新选择。', 'File not found. Check the manifest path or select it again.'],
  FILE_NOT_REGULAR: ['请选择普通文件，符号链接和特殊文件不能计算。', 'Select a regular file. Links and special files are unsupported.'],
  FILE_CHANGED: ['计算期间文件发生变化，请停止修改后重试。', 'File changed during calculation. Stop modifying it and retry.'],
  FILE_UPSTREAM_INVALID: ['TOS 返回的文件响应无效，请重新选择文件并重试。', 'TOS returned an invalid file response. Select the file again and retry.'],
  FILE_SERVICE_UNAVAILABLE: ['无法连接 TOS 文件服务，请稍后重试。', 'Cannot reach the TOS file service. Retry shortly.'],
  FILE_READ_FAILED: ['文件读取失败，请检查权限并重试。', 'File read failed. Check permissions and retry.'],
  MANIFEST_INVALID: ['清单格式无效或算法不匹配。请选择对应算法，使用 GNU 格式清单。', 'Invalid manifest or algorithm mismatch. Select the matching algorithm and use GNU format.'],
  MANIFEST_UNSAFE_PATH: ['清单含不安全的路径。请使用基准目录内的相对文件路径。', 'Unsafe manifest path. Use file paths relative to the base directory.'],
  MANIFEST_TOO_LARGE: ['清单最多支持 10,000 项、4 MiB。', 'Manifests support up to 10,000 entries and 4 MiB.'],
  CHECKSUM_BUSY: ['服务正在计算其他文件，请稍后重试。', 'The service is processing other files. Retry shortly.'],
  FILE_INVALID_PATH: ['文件路径无效，请重新选择。', 'Invalid file path. Select it again.'],
}
function failure(value: unknown) {
  if (value instanceof TosApiError) {
    if (value.kind === 'session') return text('登录已失效，正在前往 TOS 登录页。', 'Session expired. Opening TOS login.')
    if (value.kind === 'denied') return text('TOS 拒绝访问，请检查应用权限。', 'TOS denied access. Check app permissions.')
    if (value.kind === 'origin') return text('来源不匹配，请从 TOS 桌面重新打开。', 'Origin mismatch. Reopen from the TOS desktop.')
    const message = messages[value.code ?? '']
    if (message) return text(...message)
  }
  return text('操作失败，请重试。', 'Operation failed. Please retry.')
}
function choose(mode: typeof pickerMode.value) { pickerMode.value = mode; showPicker.value = true }
async function picked(result: TosFileDialogResult) {
  if (pickerMode.value === 'files') {
    for (const path of result.paths) {
      if (calculateRows.value.length >= 10000) { error.value = text('每批最多添加 10,000 个文件，请分批处理。', 'Add up to 10,000 files per batch. Split larger batches.'); break }
      if (!calculateRows.value.some(row => row.path === path)) calculateRows.value.push({ path, name: path.split('/').pop()!, state: 'waiting' })
    }
  } else if (pickerMode.value === 'base') { manifestBase.value = result.paths[0] ?? ''; verifyRows.value = [] }
  else {
    manifestPath.value = result.paths[0] ?? ''
    const filename = manifestPath.value.split('/').pop()!.toLowerCase()
    const inferred = algorithms.find(algorithm => filename.endsWith(`.${algorithm.id}sum`) || filename === `${algorithm.id}sums` || filename.endsWith(`.${algorithm.id}`))
    if (inferred) verifyAlgorithm.value = inferred.id
    await loadManifest()
  }
}
async function loadManifest() {
  error.value = ''; verifyRows.value = []; loadingManifest.value = true
  try {
    const result = await core.api.request<Manifest>('/manifest/parse', {
      method: 'POST', body: usePaste.value ? { content: pastedManifest.value, base: manifestBase.value, algorithm: verifyAlgorithm.value } : { path: manifestPath.value, algorithm: verifyAlgorithm.value }, signal: lifetime.signal,
    })
    manifestBase.value = result.base
    verifyRows.value = result.entries.map(entry => ({ ...entry, state: 'waiting' }))
  } catch (value) { error.value = failure(value) }
  finally { loadingManifest.value = false }
}
function toggleAlgorithm(id: string) {
  selected.value = selected.value.includes(id) ? selected.value.filter(value => value !== id) : [...selected.value, id]
  if (!selected.value.includes(exportAlgorithm.value)) exportAlgorithm.value = selected.value[0] ?? 'sha256'
}
async function run() {
  busy.value = true; stopped.value = false; error.value = ''
  controller = new AbortController()
  const signal = controller.signal
  const target = rows.value
  const names = tab.value === 'calculate' ? [...selected.value] : [verifyAlgorithm.value]
  target.forEach(row => { row.state = 'waiting'; row.error = undefined; row.digests = undefined })
  try {
    for (const row of target) {
      if (signal.aborted) break
      row.state = 'running'
      try {
        const result = await core.api.request<{ size: number; digests: Record<string, string> }>('/checksum', { method: 'POST', body: { path: row.path, algorithms: names }, signal, timeoutMs: 24 * 60 * 60 * 1000 })
        row.size = result.size; row.digests = result.digests
        row.state = row.expected ? (row.expected === result.digests[names[0]!] ? 'match' : 'mismatch') : 'done'
      } catch (value) {
        if (signal.aborted) { row.state = 'waiting'; break }
        row.state = 'error'; row.error = value
        if (accessFailure.value) break
      }
    }
  } finally { busy.value = false; stopped.value = signal.aborted }
}
function cancel() { controller?.abort() }
function stateLabel(row: Row) {
  return { waiting: text('待处理', 'Pending'), running: text('计算中…', 'Calculating…'), done: text('已计算', 'Calculated'), match: text('一致', 'Match'), mismatch: text('不一致', 'Mismatch'), error: text('读取失败', 'Read failed') }[row.state]
}
function sizeLabel(size?: number) {
  if (size === undefined) return ''
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']; let i = 0
  while (size >= 1024 && i < units.length - 1) { size /= 1024; i++ }
  return `${size.toLocaleString(language.value, { maximumFractionDigits: i ? 1 : 0 })} ${units[i]}`
}
function manifestLine(row: Row) {
  let name = row.path.slice(commonBase.value === '/' ? 1 : commonBase.value.length + 1)
  const escaped = /[\\\n\r]/.test(name)
  if (escaped) name = name.replace(/\\/g, '\\\\').replace(/\n/g, '\\n').replace(/\r/g, '\\r')
  return `${escaped ? '\\' : ''}${row.digests![exportAlgorithm.value]}  ${name}\n`
}
function download() {
  if (!canExport.value) return
  const blob = new Blob(calculateRows.value.map(manifestLine), { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a'); link.href = url; link.download = `checksums.${exportAlgorithm.value}sum`; link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
async function copy(value: string) {
  try { await navigator.clipboard.writeText(value); copied.value = value }
  catch { error.value = text('复制失败，请选中校验和后手动复制。', 'Copy failed. Select the checksum and copy it manually.') }
}
</script>

<template>
  <TosAppShell :title="metadata.name[language]">
    <template #icon><img class="app-title-icon" :src="appIcon" alt="" width="22" height="22" /></template>
    <div class="checksum-app">
      <div class="app-toolbar">
        <nav class="tabs" :aria-label="text('校验工具', 'Checksum tools')">
          <button :class="{ active: tab === 'calculate' }" :aria-pressed="tab === 'calculate'" :disabled="busy || loadingManifest" @click="tab = 'calculate'; error = ''"><FilePlus2 :size="16" />{{ text('计算校验和', 'Calculate') }}</button>
          <button :class="{ active: tab === 'verify' }" :aria-pressed="tab === 'verify'" :disabled="busy || loadingManifest" @click="tab = 'verify'; error = ''"><FileCheck2 :size="16" />{{ text('验证清单', 'Verify manifest') }}</button>
        </nav>
        <button class="button secondary settings-toggle" :aria-label="text('设置', 'Settings')" aria-haspopup="dialog" aria-controls="settings-dialog" @click="openSettings"><Settings2 :size="16" /><span>{{ text('设置', 'Settings') }}</span></button>
      </div>
      <p v-if="error || accessFailure" class="error notice" role="alert">{{ error || failure(accessFailure) }}</p>
      <template v-if="!accessFailure">
        <section class="task-controls">
          <template v-if="tab === 'calculate'">
            <div class="section-heading"><div><h1>{{ text('文件校验和', 'File checksums') }}</h1></div><button class="button primary" :disabled="busy" @click="choose('files')"><FilePlus2 :size="16" />{{ text('添加文件', 'Add files') }}</button></div>
            <fieldset class="algorithm-fieldset" :disabled="busy"><legend>{{ text('算法', 'Algorithms') }}</legend><label v-for="algorithm in algorithms" :key="algorithm.id" class="algorithm-option"><input type="checkbox" :checked="selected.includes(algorithm.id)" @change="toggleAlgorithm(algorithm.id)" />{{ algorithm.label }}</label></fieldset>
          </template>
          <template v-else>
            <div class="section-heading"><div><h1>{{ text('按清单验证文件', 'Verify files from a manifest') }}</h1></div><button class="button primary" :disabled="busy || loadingManifest" @click="usePaste = false; choose('manifest')"><FolderOpen :size="16" />{{ text('打开清单', 'Open manifest') }}</button></div>
            <div class="manifest-controls"><label>{{ text('清单算法', 'Manifest algorithm') }}<select v-model="verifyAlgorithm" :disabled="busy || loadingManifest" @change="verifyRows = []"><option v-for="algorithm in algorithms" :key="algorithm.id" :value="algorithm.id">{{ algorithm.label }}</option></select></label><button class="text-button" :disabled="busy || loadingManifest" @click="usePaste = !usePaste; verifyRows = []">{{ usePaste ? text('使用 NAS 清单', 'Use NAS manifest') : text('粘贴清单内容', 'Paste manifest') }}</button></div>
            <div v-if="usePaste" class="paste-fields"><label for="manifest-content">{{ text('清单内容', 'Manifest content') }}</label><textarea id="manifest-content" v-model="pastedManifest" :disabled="busy || loadingManifest" rows="4" spellcheck="false" placeholder="e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  example.txt" @input="verifyRows = []" /><label for="manifest-base">{{ text('文件基准目录', 'File base directory') }}</label><div class="path-field"><input id="manifest-base" v-model="manifestBase" :disabled="busy || loadingManifest" placeholder="/Volume1/share" @input="verifyRows = []" /><button class="button secondary" :disabled="busy || loadingManifest" @click="choose('base')">{{ text('浏览', 'Browse') }}</button></div></div>
            <p v-else-if="manifestPath" class="selected-path">{{ manifestPath }}</p>
            <button v-if="(usePaste && pastedManifest && manifestBase) || (!usePaste && manifestPath)" class="button secondary parse-button" :disabled="busy || loadingManifest" @click="loadManifest">{{ loadingManifest ? text('读取中…', 'Reading…') : text('读取清单', 'Read manifest') }}</button>
          </template>
        </section>
        <section class="file-workspace" :aria-label="text('文件列表', 'File list')">
          <div class="list-toolbar"><span>{{ rows.length }} {{ text('个文件', 'files') }}</span><button class="text-button" :disabled="busy || !rows.length" @click="tab === 'calculate' ? calculateRows = [] : verifyRows = []; stopped = false"><Trash2 :size="14" />{{ text('清空', 'Clear') }}</button></div>
          <div v-if="!rows.length" class="empty-state"><component :is="tab === 'calculate' ? FilePlus2 : FileCheck2" :size="30" :stroke-width="1.3" /><h2>{{ tab === 'calculate' ? text('添加文件开始计算', 'Add files to start') : text('打开 .sha256sum 等校验清单', 'Open a .sha256sum or other manifest') }}</h2></div>
          <ul v-else class="file-list"><li v-for="(row, index) in rows" :key="row.path" class="file-row" :class="row.state"><div class="file-heading"><div class="file-identity"><strong>{{ row.name }}</strong><span class="file-path">{{ row.path }}</span></div><span class="file-size">{{ sizeLabel(row.size) }}</span><span class="file-state">{{ stateLabel(row) }}</span><button v-if="tab === 'calculate'" class="icon-button" :disabled="busy" :aria-label="text('移除 ', 'Remove ') + row.name" :title="text('移除', 'Remove')" @click="calculateRows.splice(index, 1)"><X :size="15" /></button></div><p v-if="row.error" class="row-error">{{ failure(row.error) }}</p><div v-if="row.expected" class="digest-line expected"><span>{{ text('预期', 'Expected') }}</span><code>{{ row.expected }}</code></div><div v-for="(digest, algorithm) in row.digests" :key="algorithm" class="digest-line"><span>{{ algorithms.find(item => item.id === algorithm)?.label }}</span><code>{{ digest }}</code><button class="icon-button" :aria-label="text('复制校验和', 'Copy checksum')" :title="copied === digest ? text('已复制', 'Copied') : text('复制', 'Copy')" @click="copy(digest)"><Copy :size="13" /></button></div></li></ul>
        </section>
        <div v-if="rows.length" class="run-bar"><div class="run-status" role="status" aria-live="polite"><template v-if="busy">{{ text('正在处理', 'Processing') }} {{ completed + 1 }} / {{ rows.length }}<progress :value="completed" :max="rows.length" /></template><template v-else-if="stopped">{{ text('已取消；完成', 'Cancelled; completed') }} {{ completed }} / {{ rows.length }}</template><template v-else-if="completed">{{ text('已完成', 'Completed') }} {{ completed }} / {{ rows.length }}<span v-if="tab === 'verify'"> · {{ matched }} {{ text('项一致', 'matched') }}</span><span v-if="failed" class="failure-count"> · {{ failed }} {{ text('项需检查', 'need attention') }}</span></template><template v-else>{{ text('准备就绪', 'Ready') }}</template></div><button v-if="busy" class="button secondary" @click="cancel"><Square :size="14" />{{ text('取消', 'Cancel') }}</button><button v-else class="button primary" :disabled="loadingManifest || (tab === 'calculate' && !selected.length)" @click="run"><Play :size="15" />{{ tab === 'calculate' ? text('计算校验和', 'Calculate checksums') : text('开始验证', 'Verify files') }}</button></div>
        <section v-if="tab === 'calculate' && calculateRows.length" class="export-panel"><div><h2>{{ text('导出校验清单', 'Export checksum manifest') }}</h2><p class="muted">{{ text('基准目录：', 'Base directory: ') }}<span class="base-path">{{ commonBase }}</span></p></div><div class="export-actions"><label class="sr-only" for="export-algorithm">{{ text('导出算法', 'Export algorithm') }}</label><select id="export-algorithm" v-model="exportAlgorithm" :disabled="busy"><option v-for="algorithm in algorithms.filter(item => selected.includes(item.id))" :key="algorithm.id" :value="algorithm.id">{{ algorithm.label }}</option></select><button class="button secondary" :disabled="busy || !canExport" @click="download"><Download :size="16" />{{ text('下载清单', 'Download') }}</button></div><p v-if="!canExport" class="muted export-help">{{ text('全部计算成功后可下载。', 'Available after all files succeed.') }}</p></section>
      </template>
    </div>
    <dialog id="settings-dialog" ref="settingsDialog" class="settings-dialog" aria-labelledby="settings-title">
      <header class="settings-dialog-header">
        <h2 id="settings-title">{{ text('设置', 'Settings') }}</h2>
        <button type="button" class="icon-button" :aria-label="text('关闭', 'Close')" @click="closeSettings"><X :size="18" :stroke-width="1.6" aria-hidden="true" /></button>
      </header>
      <div class="settings-dialog-body"><TosPreferencesForm /></div>
      <footer class="settings-dialog-footer"><span class="muted">v{{ metadata.version }}</span><button type="button" class="button primary" @click="closeSettings">{{ text('完成', 'Done') }}</button></footer>
    </dialog>
    <TosFileDialog v-model="showPicker" :provider="fileProvider" :kind="pickerMode === 'base' ? 'directory' : 'file'" :multiple="pickerMode === 'files'" :title="pickerMode === 'manifest' ? text('打开校验清单', 'Open checksum manifest') : undefined" @select="picked" />
  </TosAppShell>
</template>
