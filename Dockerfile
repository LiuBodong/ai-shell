# syntax=docker/dockerfile:1
#
# ai-shell 的构建/测试镜像（不是最终发布镜像）。
# 用法（在项目根目录执行）：
#   docker build -t ai-shell-dev .
#   docker run --rm -it -v "$PWD":/workspace -w /workspace \
#     -v ai-shell-go-mod:/home/dev/go/pkg/mod \
#     -v ai-shell-go-build:/home/dev/.cache/go-build \
#     ai-shell-dev                          # 进入 zsh 交互环境
#   docker run --rm -v "$PWD":/workspace -w /workspace ai-shell-dev go test ./...
#   docker run --rm -v "$PWD":/workspace -w /workspace ai-shell-dev go build ./...
#
# 说明：
# - 基础镜像与 GitHub Actions 之类环境保持一致，版本对齐本机 go1.27.5。
# - 模块代理沿用本机 GOPROXY（goproxy.cn），GOTOOLCHAIN=local 避免容器内
#   再联网下载工具链；GOSUMDB 沿用本机设置。
# - 不使用 CGO（CGO_ENABLED=0），方便后续静态编译单文件二进制。
# - 以 uid/gid 1000 的非 root 用户运行，挂载宿主机目录构建时产物不会变成 root 所有。
#   如果宿主机 UID 不是 1000，构建时传 --build-arg UID=$(id -u) --build-arg GID=$(id -g)。
# - 本机 Docker 守护进程走代理拉镜像，但容器内默认不走代理；需要访问宿主机代理
#   或让 aishell 访问模型接口时，可加 --network=host 并传
#   -e HTTPS_PROXY=http://127.0.0.1:7897（按需）。

ARG GO_VERSION=1.27.5
FROM golang:${GO_VERSION}-bookworm

ARG UID=1000
ARG GID=1000
ARG USERNAME=dev
ARG OMZ_REPO=https://github.com/ohmyzsh/ohmyzsh.git

ENV HOME=/home/${USERNAME} \
    GOPATH=/home/${USERNAME}/go \
    GOMODCACHE=/home/${USERNAME}/go/pkg/mod \
    GOCACHE=/home/${USERNAME}/.cache/go-build \
    GOPROXY=https://goproxy.cn,direct \
    GOSUMDB=sum.golang.org \
    GOTOOLCHAIN=local \
    CGO_ENABLED=0 \
    LANG=C.UTF-8 \
    TZ=Asia/Shanghai

# zsh 用于运行插件本身以及 zpty 集成测试；其余是测试/调试所需的最小工具集
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates \
      curl \
      git \
      tzdata \
      zsh \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid "${GID}" "${USERNAME}" \
 && useradd --create-home --uid "${UID}" --gid "${GID}" --shell /bin/zsh "${USERNAME}" \
 && mkdir -p "${GOPATH}" "${GOCACHE}" \
 && chown -R "${UID}:${GID}" "/home/${USERNAME}"

USER ${USERNAME}

# 预装 Oh My Zsh，并关闭容器内自动更新检查，避免每次启动联网拖慢测试
RUN git clone --depth=1 "${OMZ_REPO}" "${HOME}/.oh-my-zsh" \
 && cp "${HOME}/.oh-my-zsh/templates/zshrc.zsh-template" "${HOME}/.zshrc" \
 && printf '\n# 容器内禁用 OMZ 自动更新\nzstyle ":omz:update" mode disabled\n' >> "${HOME}/.zshrc"

WORKDIR /workspace

CMD ["zsh"]
