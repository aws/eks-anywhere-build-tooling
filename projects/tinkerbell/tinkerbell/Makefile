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
BUILDSPECS=projects/$(COMPONENT)/buildspecs/firmware.yml $(BUILDSPECS_FOR_COMBINE_IMAGES)
BUILDSPEC_1_PLATFORM=LINUX_CONTAINER
BUILDSPEC_1_COMPUTE_TYPE=BUILD_GENERAL1_LARGE
BUILDSPEC_1_VARS_KEYS=
BUILDSPEC_2_VARS_KEYS=IMAGE_PLATFORMS
BUILDSPEC_2_VARS_VALUES=IMAGE_PLATFORMS
BUILDSPEC_2_COMPUTE_TYPE=BUILD_GENERAL1_LARGE
BUILDSPEC_2_DEPENDS_ON_OVERRIDE=BUILDSPEC_1
BUILDSPEC_3_DEPENDS_ON_OVERRIDE=BUILDSPEC_2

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

include $(BASE_DIRECTORY)/Common.mk

SNPONLY_NAME=snponly-x86_64.efi
IPXE_DIR=$(REPO)/smee/internal/ipxe/binary/file
SNPONLY_FIRMWARE=$(IPXE_DIR)/$(SNPONLY_NAME)
SNPONLY_BUILD_DIR=$(OUTPUT_DIR)/firmware
SNPONLY_S3_URI=$(ARTIFACTS_BUCKET)/$(ARTIFACTS_UPLOAD_PATH)/firmware/$(GIT_HASH)/$(SNPONLY_NAME)
SNPONLY_BUILDER=$(BASE_IMAGE_REPO)/builder-base:$(shell cat $(BASE_DIRECTORY)/BUILDER_BASE_AL2023_TAG_FILE)

# Both release jobs consume the x86 producer's output. Independent builds
# (including Prow and checksums) compile the firmware from their own checkout.
SNPONLY_RELEASE_BUILD=$(and $(filter true,$(CODEBUILD_CI)),$(filter release,$(MAKECMDGOALS)))

# Revalidate on reused workers. BuildKit caches identical inputs, and the
# embed file keeps its timestamp when the verified bytes are unchanged.
.PHONY: force-snponly
$(SNPONLY_FIRMWARE): $(GIT_PATCH_TARGET) docker/firmware/Dockerfile $(BASE_DIRECTORY)/BUILDER_BASE_AL2023_TAG_FILE force-snponly
	mkdir -p $(SNPONLY_BUILD_DIR)
ifneq ($(SNPONLY_RELEASE_BUILD),)
	aws s3 cp "$(SNPONLY_S3_URI)" "$(SNPONLY_BUILD_DIR)/$(SNPONLY_NAME)" --only-show-errors
else
	USE_BUILDX=$(if $(filter true,$(BUILDCTL_AVAILABLE)),false,true) $(BUILD_LIB)/buildkit.sh build \
		--frontend dockerfile.v0 --opt platform=linux/amd64 --opt build-arg:BUILDER_IMAGE=$(SNPONLY_BUILDER) \
		--local dockerfile=docker/firmware --local context=$(IPXE_DIR) \
		--output type=local,dest=$(SNPONLY_BUILD_DIR)
endif
	cd $(SNPONLY_BUILD_DIR) && awk '$$2 == "./$(SNPONLY_NAME)"' $(abspath $(IPXE_DIR))/script/sha512sum.txt | sha512sum -c -
	cmp -s $(SNPONLY_BUILD_DIR)/$(SNPONLY_NAME) $@ || mv $(SNPONLY_BUILD_DIR)/$(SNPONLY_NAME) $@

$(BINARY_TARGETS) $(GATHER_LICENSES_TARGETS): $(SNPONLY_FIRMWARE)

.PHONY: publish-snponly
publish-snponly: $(SNPONLY_FIRMWARE)
	aws s3 cp "$<" "$(SNPONLY_S3_URI)" --only-show-errors

# Include the notices for the iPXE firmware embedded in the server.
$(OUTPUT_DIR)/IPXE_ATTRIBUTION.txt: $(GIT_PATCH_TARGET)
	mkdir -p $(@D)
	cp $(REPO)/smee/internal/ipxe/binary/file/IPXE-LICENSES $@

$(GATHER_LICENSES_TARGETS): $(OUTPUT_DIR)/IPXE_ATTRIBUTION.txt

# tinkerbell requires glibc base for ipmitool (bmclib BMC operations)
tinkerbell/images/%: BASE_IMAGE_NAME=eks-distro-minimal-base-glibc

s3-artifacts:


########### DO NOT EDIT #############################
# To update call: make add-generated-help-block
# This is added to help document dynamic targets and support shell autocompletion
# Run make help for a formatted help block with all targets
include Help.mk
########### END GENERATED ###########################
