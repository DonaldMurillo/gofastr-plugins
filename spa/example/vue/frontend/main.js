import { createApp } from "vue";
import { createRouter, createWebHistory } from "vue-router";
import App from "./App.vue";
import Counter from "./Counter.vue";

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    { path: "/", component: Counter },
    { path: "/about", component: () => import("./About.vue") },
  ],
});

createApp(App).use(router).mount("#app");
