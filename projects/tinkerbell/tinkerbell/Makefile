BASE_DIRECTORY:=$(abspath ../../../)
GIT_TAG=$(shell cat GIT_TAG)
GOLANG_VERSION=$(shell cat GOLANG_VERSION)
REPO=tinkerbell
REPO_OWNER=tinkerbell

BASE_IMAGE_NAME?=eks-distro-minimal-base

# The mono-repo builds two main binaries:
# - tinkerbell: main binary containing smee, tink-server, tink-controller, rufio, tootles (services we use in EKS-A)
# - tink-agent: worker agent that runs on provisioned machines (replaces tink-worker)
# NOTE: tootles is the renamed hegel metadata service - EKS-A uses it.
# NOTE: secondstar (SSH over serial) is excluded via patch as EKS-A does not use it.
BINARY_TARGET_FILES=tinkerbell tink-agent
SOURCE_PATTERNS=./cmd/tinkerbell ./cmd/agent

# Image components for the mono-repo binaries
TINKERBELL_IMAGE_COMPONENT=tinkerbell/tinkerbell/tinkerbell
TINK_AGENT_IMAGE_COMPONENT=tinkerbell/tinkerbell/tink-agent

IMAGE_NAMES=tinkerbell tink-agent

DOCKERFILE_FOLDER=./docker/linux/$(IMAGE_NAME)

# Version info - matches pattern from tink/Makefile
VERSION?=$(shell git -C $(REPO) rev-parse --short HEAD)
EXTRA_GO_LDFLAGS=-X main.version=$(VERSION)

# we need to set IMAGE_BUILD_ARGS here even though its the same as the default.
# it is set in Common.mk on the images target and the combine-images target
# since combine-images has images as prereq target, the ?= does not really behavior as one might expect.
# the images target being the actual action, its version of the set takes priority and resets to empty
# setting it explicitly to empty here allows the combine-images override to take priority
IMAGE_BUILD_ARGS=

# Build configuration
BUILDSPECS=$(BUILDSPECS_FOR_COMBINE_IMAGES)
BUILDSPEC_1_COMPUTE_TYPE=BUILD_GENERAL1_LARGE

HAS_S3_ARTIFACTS=true

# Since we build the arm and amd binaries on different instances in codebuild
# we do not want to delete missing files when s3 sync-ing from local to the bucket
UPLOAD_DO_NOT_DELETE=true

# Helm chart configuration - chart is in the mono-repo at helm/tinkerbell
# The chart is renamed from "tinkerbell" to "tinkerbell-helm" via sedfile to:
# 1. Avoid map key collision with the "tinkerbell" container image in release CLI
# 2. Match the AssetName which must end with "-chart" to be recognized as helm
HAS_HELM_CHART?=true
HELM_DIRECTORY=helm/tinkerbell
HELM_SOURCE_REPOSITORY=tinkerbell
HELM_CHART_NAMES=tinkerbell-helm
HELM_DESTINATION_REPOSITORY=tinkerbell/tinkerbell/tinkerbell-helm
HELM_IMAGE_LIST=tinkerbell/tinkerbell/tinkerbell tinkerbell/tinkerbell/tink-agent

# When GIT_TAG is a commit SHA (not semver), helm package requires a valid semver version.
# Override HELM_TAG with a semver wrapper: 0.0.1-<commit>
# This must match the NonProdSourceImageTagFormat in eks-anywhere release CLI bundle_release.go
HELM_TAG=0.0.1-$(GIT_TAG)

# Exclude from upgrade buildspec until migration is complete
EXCLUDE_FROM_UPGRADE_BUILDSPEC=true

# Smee serves the x86_64 client binary from either server architecture.
PROJECT_DEPENDENCIES=eksa/tinkerbell/ipxedust
BUILDSPEC_1_DEPENDS_ON_OVERRIDE=tinkerbell_ipxedust_linux_amd64
# The unsplit checksum job builds the x86_64 firmware from this checkout.
BUILDSPEC_1_PLATFORM=LINUX_CONTAINER
IPXEDUST_PROJECT=../ipxedust
IPXEDUST_BINARY=_output/bin/ipxedust/linux-amd64/snponly.efi
SNPONLY_EFI=$(REPO)/smee/internal/ipxe/binary/file/snponly-x86_64.efi
override PROJECT_DEPENDENCIES_TARGETS=$(SNPONLY_EFI)

# Keep the dependency archive out of the Tinkerbell tarball license scan.
BINARY_DEPS_DIR=$(REPO)/out/dependencies

include $(BASE_DIRECTORY)/Common.mk

# Presubmits and checksum jobs run before a new ipxedust archive is published.
# Build on their native amd64 host. Release jobs use the staged amd64 archive.
ifeq ($(filter release,$(MAKECMDGOALS))$(BUILDER_PLATFORM_ARCH),amd64)
SNPONLY_SOURCE=$(IPXEDUST_PROJECT)/$(IPXEDUST_BINARY)
$(SNPONLY_EFI): $(GIT_PATCH_TARGET) $(IPXEDUST_PROJECT)/CHECKSUMS
	$(MAKE) -C $(IPXEDUST_PROJECT) $(IPXEDUST_BINARY) BINARY_PLATFORMS=linux/amd64 \
		CLONE_URL="$(call GET_CLONE_URL,tinkerbell,ipxedust)" PROJECT_PATH=projects/tinkerbell/ipxedust
else
SNPONLY_SOURCE=$(BINARY_DEPS_DIR)/linux-amd64/$(PROJECT_DEPENDENCIES)/snponly.efi
$(SNPONLY_EFI): $(GIT_PATCH_TARGET) $(IPXEDUST_PROJECT)/CHECKSUMS
	$(BUILD_LIB)/fetch_binaries.sh $(BINARY_DEPS_DIR) amd64/$(PROJECT_DEPENDENCIES) $(ARTIFACTS_BUCKET) $(LATEST) $(RELEASE_BRANCH)
endif
	expected=$$(awk '$$2 == "$(IPXEDUST_BINARY)" {print $$1}' $(IPXEDUST_PROJECT)/CHECKSUMS); \
		printf '%s  %s\n' "$$expected" "$(SNPONLY_SOURCE)" | sha256sum -c -
	cp $(SNPONLY_SOURCE) $@

$(OUTPUT_DIR)/IPXE_ATTRIBUTION.txt: $(IPXEDUST_PROJECT)/ATTRIBUTION.txt
	mkdir -p $(@D)
	cp $< $@

$(GATHER_LICENSES_TARGETS): $(OUTPUT_DIR)/IPXE_ATTRIBUTION.txt

# go mod vendor loads the embedded files before compilation and license collection.
$(GO_MOD_DOWNLOAD_TARGETS): $(SNPONLY_EFI)

# tinkerbell requires glibc base for ipmitool (bmclib BMC operations)
tinkerbell/images/%: BASE_IMAGE_NAME=eks-distro-minimal-base-glibc

s3-artifacts:


########### DO NOT EDIT #############################
# To update call: make add-generated-help-block
# This is added to help document dynamic targets and support shell autocompletion
# Run make help for a formatted help block with all targets
include Help.mk
########### END GENERATED ###########################
