# aishell.plugin.zsh
# 在 zsh 里用 AI 修正命令：命令不存在或执行失败时自动给出修复建议，
# 用户按回车或 y 确认后把修复命令放进命令行缓冲区，再由用户回车执行。

[[ -o interactive ]] || return 0
[[ -n $AISHELL_DISABLE ]] && return 0
zmodload zsh/parameter 2>/dev/null

# 找二进制：AISHELL_BIN 显式指定 > 插件自带 bin/ > PATH 中的 aishell
typeset -g AISHELL_BIN=${AISHELL_BIN:-}
if [[ -z $AISHELL_BIN ]]; then
  if [[ -x ${0:A:h}/bin/aishell ]]; then
    AISHELL_BIN=${0:A:h}/bin/aishell
  elif (( $+commands[aishell] )); then
    AISHELL_BIN=${commands[aishell]}
  else
    return 0
  fi
fi

typeset -g  _AISHELL_INSIDE=0 _AISHELL_HAS_PREV_CNF=0 _AISHELL_LAST_CMD=""
typeset -gi _AISHELL_LAST_EXIT=0 _AISHELL_HAS_CMD=0
typeset -gi _AISHELL_TIMEOUT_MS=${AISHELL_TIMEOUT_MS:-3000}

# command_not_found_handler 运行在子 shell 里，print -z 影响不到当前 shell；
# 确认后的命令写进这个临时文件，由主 shell 的 precmd 钩子压入缓冲区。
typeset -g _AISHELL_PENDING
if [[ -n $XDG_RUNTIME_DIR && -d $XDG_RUNTIME_DIR && -w $XDG_RUNTIME_DIR ]]; then
  _AISHELL_PENDING=$XDG_RUNTIME_DIR/aishell-${UID}-$$.pending
else
  _AISHELL_PENDING=${TMPDIR:-/tmp}/aishell-${UID}-$$.pending
fi

# 已有 command_not_found_handler（如 OMZ 的 command-not-found 插件）先备份
if (( ! ${+_AISHELL_LOADED} )) && (( $+functions[command_not_found_handler] )); then
  functions[_aishell_prev_cnf]=$functions[command_not_found_handler]
  _AISHELL_HAS_PREV_CNF=1
fi
typeset -gi _AISHELL_LOADED=1

_aishell_call() {
  # 用法：_aishell_call <mode> <input>；成功时结果放在 REPLY 里
  local mode=$1 input=$2 out rc
  local -a alias_names function_names builtin_names
  alias_names=(${(k)aliases})
  function_names=(${(k)functions})
  builtin_names=(${(k)builtins})
  _AISHELL_INSIDE=1
  out=$("$AISHELL_BIN" suggest \
          --mode "$mode" \
          --input "$input" \
          --cwd "$PWD" \
          --last-cmd "$_AISHELL_LAST_CMD" \
          --last-exit "$_AISHELL_LAST_EXIT" \
          --timeout-ms "$_AISHELL_TIMEOUT_MS" \
          --zsh-version "$ZSH_VERSION" \
          --aliases "${(j:,:)alias_names}" \
          --functions "${(j:,:)function_names}" \
          --builtins "${(j:,:)builtin_names}" \
          2>/dev/tty)
  rc=$?
  _AISHELL_INSIDE=0
  (( rc == 0 || rc == 10 )) || return $rc
  [[ -n $out ]] || return 1
  REPLY=$out
}

_aishell_confirm() {
  local ans
  print -r -- "aishell: 建议命令：$REPLY" >/dev/tty
  print -n "aishell: 是否自动修复？[Y/n] " >/dev/tty
  IFS= read -r ans </dev/tty || return 1
  ans=${ans//[[:space:]]/}
  [[ -z $ans || ${ans:0:1} == [yY] ]]
}

_aishell_cnf_fallback() {
  local cmd=$1; shift
  if (( _AISHELL_HAS_PREV_CNF )); then
    _aishell_prev_cnf "$cmd" "$@" || true
  else
    print -u2 "zsh: command not found: $cmd"
  fi
  # 统一返回 127，避免 precmd 把“命令不存在”再当成失败命令触发一次修复
  return 127
}

# 命令不存在时自动给出修复建议
command_not_found_handler() {
  emulate -L zsh
  local cmd=$1; shift
  if (( _AISHELL_INSIDE )); then
    print -u2 "zsh: command not found: $cmd"
    return 127
  fi
  if _aishell_call fix-notfound "$cmd${*:+ $*}"; then
    if _aishell_confirm; then
      print -r -- "$REPLY" >| "$_AISHELL_PENDING" 2>/dev/null && return 0
    fi
  fi
  _aishell_cnf_fallback "$cmd" "$@"
  return $?
}

# 记录上一条命令与退出码
_aishell_preexec() {
  _AISHELL_LAST_CMD=$1
  _AISHELL_HAS_CMD=1
}

_aishell_precmd() {
  _AISHELL_LAST_EXIT=$?
  # 命令不存在时确认过的修复命令在这里压入缓冲区
  if [[ -s $_AISHELL_PENDING ]]; then
    local pending_cmd
    pending_cmd=$(<"$_AISHELL_PENDING")
    rm -f -- "$_AISHELL_PENDING" 2>/dev/null
    [[ -n $pending_cmd ]] && print -z -- "$pending_cmd"
    _AISHELL_HAS_CMD=0
    return
  fi
  (( _AISHELL_HAS_CMD )) || return
  local last_exit=$_AISHELL_LAST_EXIT
  local last_cmd=$_AISHELL_LAST_CMD
  _AISHELL_HAS_CMD=0
  # 127 是命令不存在（交给上面的 handler），128+ 是被信号中断
  if (( last_exit == 0 || last_exit == 127 || last_exit >= 128 )) || [[ -z $last_cmd ]]; then
    return
  fi
  _aishell_call fix-fail "$last_cmd" || return
  _aishell_confirm && print -z -- "$REPLY"
}

autoload -Uz add-zsh-hook
add-zsh-hook -d preexec _aishell_preexec 2>/dev/null
add-zsh-hook -d precmd  _aishell_precmd  2>/dev/null
add-zsh-hook preexec _aishell_preexec
add-zsh-hook precmd  _aishell_precmd
