export default {
  name: "CPA Quota",
  slug: "cpa-quota",
  identifier: "app.cpaquota.desktop",
  version: "0.2.0",
  main: "./cmd/app",
  bindings: "frontend/src/bindings/system.ts",
  devUrl: "http://127.0.0.1:5173",
  devCommand: "pnpm --dir frontend dev",
  buildCommand: "pnpm --dir frontend build",
  frontendDist: "frontend/dist",
  out: "build",
  // P3-10 已选定方案 B（Dial Spark）并生成 resources/icon.png。
  icon: "resources/icon.png",
  windows: {
    displayName: "CPA Quota",
    installDirName: "CPA Quota",
    // 签名命令不得入库：在本地设置 CPA_QUOTA_WINDOWS_SIGN_COMMAND 后启用。
    // mygo 会将 %1 替换为待签名文件路径。
    // signCommand: process.env.CPA_QUOTA_WINDOWS_SIGN_COMMAND ?? "",
  },
};
