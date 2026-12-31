<script setup>
import { ref, inject } from 'vue'
import { post, setToken } from '../api'
import Icon from '../components/Icon.vue'

const emit = defineEmits(['logged'])
const toast = inject('toast')
const username = ref('admin')
const password = ref('')
const loading = ref(false)
const errorMsg = ref('')

async function submit() {
  errorMsg.value = ''
  if (!password.value) { errorMsg.value = '请输入管理员密码'; return }
  loading.value = true
  try {
    const res = await post('/login', { username: username.value, password: password.value })
    setToken(res.token)
    toast('登录成功')
    emit('logged')
  } catch (e) {
    errorMsg.value = e.message
  } finally {
    loading.value = false
  }
}

const features = [
  { icon: 'layers', text: '静态站点与动态应用托管' },
  { icon: 'share', text: '反向代理、HTTPS 与重定向' },
  { icon: 'activity', text: '主机、进程与访问实时监控' },
  { icon: 'bell', text: 'ClawHub 推送与远程命令' }
]
</script>

<template>
  <div class="login-page">
    <section class="login-art">
      <div class="row gap-8" style="position:relative;z-index:1">
        <div class="brand-mark">N</div>
        <div>
          <div class="brand-name" style="font-size:15px">OneNginx</div>
          <div class="brand-sub">Edge Console</div>
        </div>
      </div>
      <div class="login-art-body">
        <h1>轻量、可控的<br /><span>边缘网关控制台</span></h1>
        <p>在一个控制台里管理 Nginx 网关、站点进程、证书与域名规则，实时掌握主机与每个站点的资源占用。</p>
        <div class="login-features">
          <div v-for="f in features" :key="f.text" class="login-feature"><Icon :name="f.icon" :size="15" />{{ f.text }}</div>
        </div>
      </div>
      <div class="small" style="position:relative;z-index:1;color:#64748b">OneNginx · Nginx 可视化托管平台</div>
    </section>

    <section class="login-right">
      <form class="login-card" @submit.prevent="submit">
        <h2>登录控制台</h2>
        <p>请输入管理员账号与密码</p>
        <div class="field" style="margin-bottom:12px">
          <label>用户名</label>
          <div class="input-group">
            <Icon name="lock" :size="14" />
            <input class="input" v-model="username" autocomplete="username" placeholder="admin" />
          </div>
        </div>
        <div class="field">
          <label>密码</label>
          <div class="input-group">
            <Icon name="key" :size="14" />
            <input class="input" type="password" v-model="password" autocomplete="current-password" placeholder="输入管理员密码" />
          </div>
        </div>
        <div v-if="errorMsg" class="alert-banner err" style="margin-top:12px"><Icon name="alert" :size="15" /><div>{{ errorMsg }}</div></div>
        <button class="btn btn-primary" style="width:100%;margin-top:18px;height:38px" :disabled="loading">
          <Icon :name="loading ? 'refresh' : 'arrowRight'" :size="15" :class="{ spin: loading }" /> {{ loading ? '登录中…' : '进入控制台' }}
        </button>
        <div class="login-foot">
          首次启动的初始密码见 data/db/initial-password.txt<br />或通过 ADMIN_PASSWORD 环境变量指定
        </div>
      </form>
    </section>
  </div>
</template>
