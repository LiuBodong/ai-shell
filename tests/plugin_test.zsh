#!/usr/bin/env zsh
# 用 zpty 启动交互式 zsh，验证插件行为：
# 命令不存在/执行失败时自动弹出修复建议，回车或 y 确认后填入缓冲区，不自动执行。
emulate -L zsh

ROOT=${0:A:h:h}
TMP=$(mktemp -d)
FAKE=$TMP/aishell
LOG=$TMP/calls.log
FLAG=$TMP/exec_flag

cat > "$FAKE" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FAKE_LOG"
if [[ ${FAKE_MODE:-ok} == fail ]]; then
  exit 1
fi
if [[ ${FAKE_MODE:-ok} == block ]]; then
  echo "aishell: 已拦截：测试拦截" >&2
  exit 20
fi
[[ -n ${FAKE_STDERR:-} ]] && printf '%s\n' "$FAKE_STDERR" >&2
printf '%s\n' "$FAKE_OUT"
exit "${FAKE_RC:-0}"
EOF
chmod +x "$FAKE"

PASS=0
FAIL=0
TEST_OUT=""

cleanup() {
  zpty -d aishell_test 2>/dev/null
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() {
  print -u2 "  ✗ $1"
  (( FAIL++ ))
}
pass() {
  print "  ✓ $1"
  (( PASS++ ))
}

zpty_expect() {
  local pattern=$1 timeout=${2:-5} chunk
  local deadline=$(( SECONDS + timeout ))
  while (( SECONDS < deadline )); do
    chunk=""
    while zpty -rt aishell_test chunk 2>/dev/null; do
      TEST_OUT+=$chunk
      chunk=""
    done
    if [[ $TEST_OUT == *"$pattern"* ]]; then
      TEST_OUT=${TEST_OUT#*"$pattern"}
      return 0
    fi
    sleep 0.05
  done
  print -u2 "  超时等待 [$pattern]，当前输出："
  print -u2 -r -- "$TEST_OUT"
  return 1
}

send() { zpty -w aishell_test "$1" }
send_keys() { zpty -w -n aishell_test "$1" }

assert_log() {
  if grep -qF -- "$1" "$LOG"; then
    pass "调用参数包含: $1"
  else
    fail "调用参数缺少: $1（日志：$(cat "$LOG" 2>/dev/null | tr '\n' ';')）"
  fi
}

log_count() { wc -l < "$LOG" 2>/dev/null || print 0 }

zmodload zsh/zpty
zpty -b aishell_test zsh -f -i

send "export AISHELL_BIN='$FAKE'"
send "export FAKE_LOG='$LOG'"
send "export FAKE_OUT='touch $FLAG'"
send "export PS1='PROMPT> '"
send "source '$ROOT/aishell.plugin.zsh'"
send "echo READY"
if ! zpty_expect "READY" 5; then
  print -u2 "无法启动测试 shell"
  exit 1
fi
zpty_expect "PROMPT> " 5

print "测试 1：命令不存在，回车确认后填入缓冲区"
rm -f "$FLAG"
send "把文件列出来"
if zpty_expect "exec_flag" 10; then
  pass "自动显示建议命令"
else
  fail "没有显示建议命令"
fi
if zpty_expect "是否自动修复？" 5; then
  pass "弹出是否修复确认"
else
  fail "没有弹出确认提示"
fi
send_keys $'\n'
if zpty_expect "exec_flag" 5; then
  pass "回车确认后命令进入缓冲区"
else
  fail "回车确认后缓冲区没有命令"
fi
sleep 0.4
if [[ -e $FLAG ]]; then
  fail "命令被自动执行了"
else
  pass "确认后未自动执行"
fi
assert_log "--mode fix-notfound --input 把文件列出来"
send_keys $'\n'
zpty_expect "PROMPT> " 5
if [[ -e $FLAG ]]; then
  pass "再按回车才执行"
else
  fail "再按回车没有执行"
fi

print "测试 2：命令不存在，输入 y 确认"
rm -f "$FLAG"
send "nosuchcmd --flag"
zpty_expect "exec_flag" 10
zpty_expect "是否自动修复？" 5
send_keys $'y\n'
if zpty_expect "exec_flag" 5; then
  pass "y 确认后命令进入缓冲区"
else
  fail "y 确认后缓冲区没有命令"
fi
sleep 0.3
[[ -e $FLAG ]] && fail "y 确认后自动执行了" || pass "y 确认后未自动执行"
assert_log "--mode fix-notfound --input nosuchcmd --flag"
send_keys $'\x03'
zpty_expect "PROMPT> " 5

print "测试 3：命令不存在，输入 n 拒绝后回退原生报错"
rm -f "$FLAG"
send "nosuchcmd2"
zpty_expect "exec_flag" 10
zpty_expect "是否自动修复？" 5
send_keys $'n\n'
if zpty_expect "zsh: command not found: nosuchcmd2" 5; then
  pass "拒绝后显示原生报错"
else
  fail "拒绝后没有显示原生报错"
fi
zpty_expect "PROMPT> " 5
[[ -e $FLAG ]] && fail "拒绝后仍执行了命令" || pass "拒绝后未执行"

print "测试 4：上一条命令失败时自动弹出修复"
rm -f "$FLAG"
send "false"
if zpty_expect "exec_flag" 10; then
  pass "自动显示修复命令"
else
  fail "没有显示修复命令"
fi
if zpty_expect "是否自动修复？" 5; then
  pass "弹出是否修复确认"
else
  fail "没有弹出确认提示"
fi
assert_log "--mode fix-fail --input false"
assert_log "--last-exit 1"
send_keys $'y\n'
zpty_expect "exec_flag" 5
sleep 0.3
[[ -e $FLAG ]] && fail "修复命令被自动执行了" || pass "修复命令未自动执行"
send_keys $'\n'
zpty_expect "PROMPT> " 5
[[ -e $FLAG ]] && pass "回车后执行修复命令" || fail "回车后没有执行修复命令"

print "测试 5：上一条命令失败，输入 n 拒绝"
send "false"
zpty_expect "exec_flag" 10
zpty_expect "是否自动修复？" 5
send_keys $'n\n'
zpty_expect "PROMPT> " 5
pass "拒绝后回到普通提示符"

print "测试 6：Ctrl+C 中断的命令不触发修复"
before=$(log_count)
send "sleep 5"
sleep 0.4
send_keys $'\x03'
zpty_expect "PROMPT> " 5
after=$(log_count)
if (( after == before )); then
  pass "信号中断不触发 AI 调用"
else
  fail "信号中断仍触发了 AI 调用"
fi

print "测试 7：aishell 调用失败时回退原生行为"
send "export FAKE_MODE=fail"
zpty_expect "PROMPT> " 5
send "nosuchcmd3"
if zpty_expect "zsh: command not found: nosuchcmd3" 5; then
  pass "命令不存在时回退原生报错"
else
  fail "命令不存在时没有回退原生报错"
fi
zpty_expect "PROMPT> " 5
before=$(log_count)
send "false"
if zpty_expect "PROMPT> " 5; then
  pass "失败命令调用出错时静默回到提示符"
else
  fail "失败命令调用出错后卡住"
fi
after=$(log_count)
(( after > before )) && pass "失败命令确实调用了 aishell" || fail "失败命令没有调用 aishell"
send "export FAKE_MODE=ok"
zpty_expect "PROMPT> " 5

print "测试 8：被安全策略拦截时回退原生报错"
send "export FAKE_MODE=block"
zpty_expect "PROMPT> " 5
send "nosuchcmd4"
if zpty_expect "zsh: command not found: nosuchcmd4" 5; then
  pass "拦截后回退原生报错"
else
  fail "拦截后没有回退原生报错"
fi
zpty_expect "PROMPT> " 5

print "测试 9：风险命令提示确认后才进入缓冲区"
send "export FAKE_MODE=ok; export FAKE_RC=10; export FAKE_STDERR='aishell: 风险提示：测试风险（请确认后再执行）'"
zpty_expect "PROMPT> " 5
rm -f "$FLAG"
send "nosuchrisk"
if zpty_expect "风险提示" 10; then
  pass "显示风险提示"
else
  fail "没有显示风险提示"
fi
zpty_expect "exec_flag" 5
if zpty_expect "是否自动修复？" 5; then
  pass "风险命令仍弹出确认提示"
else
  fail "风险命令没有弹出确认提示"
fi
send_keys $'y\n'
zpty_expect "exec_flag" 5
sleep 0.3
[[ -e $FLAG ]] && fail "风险命令在确认前被自动执行了" || pass "风险命令在确认前未执行"
send_keys $'\n'
zpty_expect "PROMPT> " 5
[[ -e $FLAG ]] && pass "确认并回车后执行风险命令" || fail "确认后没有执行风险命令"
send "export FAKE_RC=0; export FAKE_STDERR=''"
zpty_expect "PROMPT> " 5

print
print "通过 $PASS 项，失败 $FAIL 项"
(( FAIL == 0 ))
