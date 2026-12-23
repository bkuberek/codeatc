# Homebrew formula for CodeATC, for a tap (for example <owner>/homebrew-tap, as Formula/codeatc.rb).
#
# Not published: no tap exists yet. A release fills in the version and the four sha256 values from the release's
# checksums.txt (see packaging/README.md); until then each REPLACE_WITH_SHA256_* value makes an install fail, which is
# the point. GoReleaser's `brews` section could generate this file instead; it is not configured.
class Codeatc < Formula
  desc "Supervise Claude Code and Codex sessions from one console"
  homepage "https://codeatc.com"
  version "0.3.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/bkuberek/codeatc/releases/download/v#{version}/codeatc_#{version}_darwin_arm64.tar.gz"
      sha256 "REPLACE_WITH_SHA256_DARWIN_ARM64"
    end
    on_intel do
      url "https://github.com/bkuberek/codeatc/releases/download/v#{version}/codeatc_#{version}_darwin_amd64.tar.gz"
      sha256 "REPLACE_WITH_SHA256_DARWIN_AMD64"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/bkuberek/codeatc/releases/download/v#{version}/codeatc_#{version}_linux_arm64.tar.gz"
      sha256 "REPLACE_WITH_SHA256_LINUX_ARM64"
    end
    on_intel do
      url "https://github.com/bkuberek/codeatc/releases/download/v#{version}/codeatc_#{version}_linux_amd64.tar.gz"
      sha256 "REPLACE_WITH_SHA256_LINUX_AMD64"
    end
  end

  depends_on "tmux"

  def install
    bin.install "atc-tower", "atcd", "atc"
    # lab, a symbolic link to atc, kept until v0.4.0 (an install of Lab Console upgrades in place).
    bin.install_symlink "atc" => "lab"
  end

  def caveats
    <<~EOS
      Set CodeATC up on this machine as yourself, not as root:
        atc-tower setup local

      That installs the console and the machine daemon as user services and prints the owner token once.
      After `brew upgrade codeatc`, restart the services so they run the new binaries.
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/atc --version")
    assert_match version.to_s, shell_output("#{bin}/atcd --version")
    assert_predicate bin/"lab", :symlink?
  end
end
