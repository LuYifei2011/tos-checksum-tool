# TOS 校验和工具

<!-- impeccable:product-schema 1 -->

## Platform

web

## Product Purpose

为 TOS 用户计算 NAS 文件校验和，并生成、验证校验清单。

## Operating Context

TOS 7 应用窗口，使用现有 Vue 3、TypeScript、Go 与 TOS App Kit。保留平台认证、中文和英文、浅色和深色主题。

## Capabilities and Constraints

用户已确认首版：默认 SHA-256，支持 MD5、SHA-1、SHA-224、SHA-384、SHA-512，多文件计算、下载清单和按清单逐项验证。
清单使用 GNU sum 文本格式。文件使用当前 TOS 用户的 HTTP 文件 API 权限读取。NAS 实机安装与权限验收另行记录。
