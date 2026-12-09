# PRD: 权限组成员管理保存后自动关闭弹窗

## Problem

权限组页「成员管理」弹窗（`GroupUsersDialog`）保存成功后保持打开（仅显示
「已保存」提示），需要手动点取消才能回去。同页的 `GroupFormDialog` 惯例是
**页面在 `@saved` 回调里关闭弹窗**（`onFormSaved` 置 `formOpen=false` 并
toast + 刷新），成员弹窗没有对齐。

## Fix

`web/src/pages/GroupsPage.vue` 的 `onMembersSaved` 增加置空
`membersTarget`（弹窗 `:open="membersTarget !== null"`，置空即关闭），
保持 toast「成员列表已更新」与 `load()` 刷新不变。组件本身不改（`saved`
事件的语义仍是"保存成功"，是否关闭由页面决定，与表单弹窗一致）。

## Acceptance Criteria

- [ ] 保存成员成功后弹窗自动关闭，列表成员数刷新，出现成功 toast。
- [ ] 保存失败（接口报错）时弹窗不关闭、错误横幅展示。
- [ ] `npm run typecheck` + `npm run lint` 通过。
